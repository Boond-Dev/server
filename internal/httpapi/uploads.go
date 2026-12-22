package httpapi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"mime"
	"net/http"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/boond-dev/server/internal/domain"
	"github.com/boond-dev/server/internal/platform"
	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

func (s *Server) uploadFile(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	if s.blobs == nil {
		s.fail(w, r, domain.Internal(errors.New("storage is not configured")))
		return
	}
	extendReadDeadline(w, 15*time.Minute)
	extendWriteDeadline(w, 2*time.Minute)
	r.Body = http.MaxBytesReader(w, r.Body, s.cfg.MaxUploadBytes+(2<<20))
	if err := r.ParseMultipartForm(16 << 20); err != nil {
		s.fail(w, r, domain.NewError(http.StatusRequestEntityTooLarge, "file_size_limit", "File size limit"))
		return
	}
	defer r.MultipartForm.RemoveAll()
	fh, header, err := r.FormFile("file")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"result": false, "error": -1, "errorMessage": "no file"})
		return
	}
	defer fh.Close()
	if header.Size > s.cfg.MaxUploadBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"result": false, "error": "file_size_limit", "errorMessage": "File size limit"})
		return
	}
	reserved, err := s.store.ReserveFileUsage(r.Context(), u.ID, header.Size)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !reserved {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"result": false, "error": "file_size_limit", "errorMessage": "File size limit"})
		return
	}
	release := func() { _ = s.store.AddFileUsage(context.Background(), u.ID, -header.Size) }
	committed := false
	defer func() {
		if !committed {
			release()
		}
	}()
	head := make([]byte, 512)
	n, _ := io.ReadFull(fh, head)
	head = head[:n]
	ct := http.DetectContentType(head)
	if !allowedUploadType(ct) {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"result": false, "error": "file_invalid", "errorMessage": "File is invalid"})
		return
	}
	if _, err := fh.Seek(0, io.SeekStart); err != nil {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"result": false, "error": "file_invalid", "errorMessage": "File is invalid"})
		return
	}
	collectionID := int64(-1)
	if raw := r.FormValue("collectionId"); raw != "" {
		if id, err := parseNumericID(raw); err == nil {
			collectionID = id
		}
	}
	name := sanitizeFilename(header.Filename)
	if name == "" {
		name = "file"
	}
	key := fmt.Sprintf("files/%d/%s/%s", u.ID, platform.RandomToken(8), name)
	if _, err := s.blobs.Put(key, fh, s.cfg.MaxUploadBytes); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "limit") {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"result": false, "error": "file_size_limit", "errorMessage": "File size limit"})
			return
		}
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"result": false, "error": "file_invalid", "errorMessage": "File is invalid"})
		return
	}
	title := strings.TrimSpace(r.FormValue("title"))
	if title == "" {
		title = name
	}
	typ := fileRaindropType(ct)
	placeholder := s.cfg.APIURL.String() + "/file/" + platform.RandomToken(8)
	item, err := s.store.CreateRaindrop(r.Context(), u.ID, domain.RaindropInput{
		Link:         &placeholder,
		Title:        &title,
		CollectionID: &collectionID,
		Type:         &typ,
	})
	if err != nil {
		_ = s.blobs.Delete(key)
		s.fail(w, r, err)
		return
	}
	link := strings.TrimRight(s.cfg.APIURL.String(), "/") + fmt.Sprintf("/v1/raindrop/%d/file", item.ID)
	meta := domain.File{Name: name, Size: header.Size, Type: ct, Key: key}
	if err := s.store.SetRaindropFile(r.Context(), u.ID, item.ID, meta, link); err != nil {
		_ = s.blobs.Delete(key)
		s.fail(w, r, err)
		return
	}
	committed = true
	fresh, err := s.store.GetRaindrop(r.Context(), u.ID, item.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true, "item": fresh})
}

func (s *Server) uploadRaindropCover(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	id, err := parseID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	item, err := s.store.GetRaindrop(r.Context(), u.ID, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !s.store.CanSetRaindropCover(r.Context(), u.ID, item) {
		s.fail(w, r, domain.Forbidden("no write access"))
		return
	}
	oldCover := item.Cover
	url, err := s.saveImage(w, r, u.ID, "covers/raindrop", fmt.Sprint(id), "cover", 20<<20, 0)
	if err != nil {
		writeUploadImageError(w, err)
		return
	}
	item, err = s.store.SetRaindropCover(r.Context(), u.ID, id, url)
	if err != nil {
		s.deleteMedia(u.ID, url)
		s.fail(w, r, err)
		return
	}
	s.deleteMedia(u.ID, oldCover)
	writeJSON(w, http.StatusOK, map[string]any{"result": true, "item": item})
}

func (s *Server) uploadCollectionCover(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	id, err := parseID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	collection, err := s.store.GetCollection(r.Context(), u.ID, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if collection.Access.Level != 4 {
		s.fail(w, r, domain.Forbidden("only the owner can set a cover"))
		return
	}
	oldCover := ""
	if len(collection.Cover) > 0 {
		oldCover = collection.Cover[0]
	}
	url, err := s.saveImage(w, r, u.ID, "covers/collection", fmt.Sprint(id), "cover", 20<<20, 0)
	if err != nil {
		writeUploadImageError(w, err)
		return
	}
	c, err := s.store.SetCollectionCover(r.Context(), u.ID, id, url)
	if err != nil {
		s.deleteMedia(u.ID, url)
		s.fail(w, r, err)
		return
	}
	s.deleteMedia(u.ID, oldCover)
	writeJSON(w, http.StatusOK, map[string]any{"result": true, "item": c})
}

func (s *Server) uploadAvatar(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	oldAvatar := u.Avatar
	url, err := s.saveImage(w, r, u.ID, "avatars", fmt.Sprint(u.ID), "avatar", 10<<20, 512)
	if err != nil {
		writeUploadImageError(w, err)
		return
	}
	if err := s.store.SetAvatar(r.Context(), u.ID, url); err != nil {
		s.deleteMedia(u.ID, url)
		s.fail(w, r, err)
		return
	}
	s.deleteMedia(u.ID, oldAvatar)
	fresh, _ := s.store.GetUserByID(r.Context(), u.ID)
	if fresh == nil {
		fresh = u
	}
	// `user` is the current web-client contract; `item` keeps older clients
	// working when they expect the uploaded object under that key.
	writeJSON(w, http.StatusOK, map[string]any{"result": true, "user": fresh, "item": fresh})
}

func (s *Server) saveImage(w http.ResponseWriter, r *http.Request, userID int64, prefix, id, field string, max int64, square int) (string, error) {
	if s.blobs == nil {
		return "", errors.New("storage is not configured")
	}
	r.Body = http.MaxBytesReader(w, r.Body, max+(1<<20))
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		return "", errImageTooLarge
	}
	defer r.MultipartForm.RemoveAll()
	fh, header, err := r.FormFile(field)
	if err != nil {
		return "", errNoImage
	}
	defer fh.Close()
	if header.Size > max {
		return "", errImageTooLarge
	}
	head := make([]byte, 512)
	n, _ := io.ReadFull(fh, head)
	head = head[:n]
	ct := http.DetectContentType(head)
	ext := imageExt(ct)
	if ext == "" {
		return "", errImageInvalid
	}
	if _, err := fh.Seek(0, io.SeekStart); err != nil {
		return "", errImageInvalid
	}
	data, err := io.ReadAll(io.LimitReader(fh, max+1))
	if err != nil || int64(len(data)) > max {
		return "", errImageTooLarge
	}
	if square > 0 {
		s.imageSlots <- struct{}{}
		data, err = squareJPEG(data, square, s.cfg.MaxImagePixels)
		<-s.imageSlots
		if err != nil {
			if errors.Is(err, errImageTooLarge) {
				return "", errImageTooLarge
			}
			return "", errImageInvalid
		}
		ext = ".jpg"
	}
	key := fmt.Sprintf("%s/%d/%s/%s%s", prefix, userID, id, platform.RandomToken(8), ext)
	reserved, err := s.store.ReserveFileUsage(r.Context(), userID, int64(len(data)))
	if err != nil {
		return "", err
	}
	if !reserved {
		return "", errImageTooLarge
	}
	if _, err := s.blobs.Put(key, bytes.NewReader(data), max); err != nil {
		_ = s.store.AddFileUsage(context.Background(), userID, -int64(len(data)))
		return "", errImageInvalid
	}
	return strings.TrimRight(s.cfg.MediaURL.String(), "/") + "/" + key, nil
}

func squareJPEG(data []byte, size int, maxPixels int64) ([]byte, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if int64(cfg.Width)*int64(cfg.Height) > maxPixels || cfg.Width > 8192 || cfg.Height > 8192 {
		return nil, errImageTooLarge
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	b := img.Bounds()
	side := b.Dx()
	if b.Dy() < side {
		side = b.Dy()
	}
	if side <= 0 {
		return nil, errImageInvalid
	}
	x := b.Min.X + (b.Dx()-side)/2
	y := b.Min.Y + (b.Dy()-side)/2
	src := img.(interface {
		SubImage(image.Rectangle) image.Image
	}).SubImage(image.Rect(x, y, x+side, y+side))
	dst := image.NewRGBA(image.Rect(0, 0, size, size))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), xdraw.Over, nil)
	var out bytes.Buffer
	if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: 90}); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

var (
	errNoImage       = errors.New("no image")
	errImageTooLarge = errors.New("image too large")
	errImageInvalid  = errors.New("image invalid")
)

func writeUploadImageError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errNoImage):
		writeJSON(w, http.StatusBadRequest, map[string]any{"result": false, "error": -1, "errorMessage": "no file"})
	case errors.Is(err, errImageTooLarge):
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"result": false, "error": "file_size_limit", "errorMessage": "File size limit"})
	default:
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"result": false, "error": "file_invalid", "errorMessage": "File is invalid"})
	}
}

func (s *Server) downloadFile(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	id, err := parseID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	item, err := s.store.GetRaindrop(r.Context(), u.ID, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if item.File == nil || item.File.Key == "" || s.blobs == nil {
		s.fail(w, r, domain.NotFound("file not found"))
		return
	}
	f, size, err := s.blobs.Open(item.File.Key)
	if err != nil {
		s.fail(w, r, domain.NotFound("file not found"))
		return
	}
	defer f.Close()
	extendWriteDeadline(w, 15*time.Minute)
	w.Header().Set("Content-Type", item.File.Type)
	w.Header().Set("Content-Disposition", contentDisposition(item.File.Name, r.URL.Query().Has("download")))
	w.Header().Set("Cache-Control", "private, max-age=60")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	http.ServeContent(w, r, item.File.Name, time.Time{}, io.NewSectionReader(f, 0, size))
}

func (s *Server) deleteMedia(userID int64, raw string) {
	if s.blobs == nil || raw == "" {
		return
	}
	base := strings.TrimRight(s.cfg.MediaURL.String(), "/") + "/"
	if !strings.HasPrefix(raw, base) {
		return
	}
	key := strings.TrimPrefix(raw, base)
	// Media URLs are user-settable (a cover or avatar may be any https URL), so
	// without an ownership check a user could point their cover at somebody
	// else's blob and have this delete it.
	if !mediaKeyOwnedBy(key, userID) {
		return
	}
	if f, size, err := s.blobs.Open(key); err == nil {
		_ = f.Close()
		_ = s.store.AddFileUsage(context.Background(), userID, -size)
	}
	_ = s.blobs.Delete(key)
}

// mediaKeyOwnedBy reports whether a blob key belongs to the given user. Keys are
// built as <kind>/<userID>/... (see saveImage and the file upload handler).
func mediaKeyOwnedBy(key string, userID int64) bool {
	parts := strings.Split(strings.TrimPrefix(key, "/"), "/")
	uid := strconv.FormatInt(userID, 10)
	switch {
	case len(parts) >= 3 && parts[0] == "covers":
		return parts[2] == uid
	case len(parts) >= 2:
		switch parts[0] {
		case "avatars", "oauth-icons", "files":
			return parts[1] == uid
		}
	}
	return false
}

func (s *Server) media(w http.ResponseWriter, r *http.Request) {
	if s.blobs == nil {
		http.NotFound(w, r)
		return
	}
	key := strings.TrimPrefix(pathParam(r, "*"), "/")
	if !strings.HasPrefix(key, "covers/") && !strings.HasPrefix(key, "avatars/") &&
		!strings.HasPrefix(key, "oauth-icons/") {
		http.NotFound(w, r)
		return
	}
	f, size, err := s.blobs.Open(key)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	extendWriteDeadline(w, 10*time.Minute)
	ct := mime.TypeByExtension(path.Ext(key))
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	// The web client can run on a different origin from the API. When that page
	// enables COEP, cross-origin avatar/cover images need an explicit CORP grant.
	w.Header().Set("Cross-Origin-Resource-Policy", "cross-origin")
	http.ServeContent(w, r, filepath.Base(key), time.Time{}, io.NewSectionReader(f, 0, size))
}

func allowedUploadType(raw string) bool {
	ct, _, err := mime.ParseMediaType(raw)
	if err != nil {
		return false
	}
	if strings.HasPrefix(ct, "image/") {
		return ct != "image/svg+xml"
	}
	if strings.HasPrefix(ct, "audio/") || strings.HasPrefix(ct, "video/") {
		return true
	}
	switch ct {
	case "application/pdf", "application/epub+zip", "application/zip",
		"application/octet-stream", "text/plain", "application/json":
		return true
	}
	return false
}

func fileRaindropType(raw string) string {
	ct, _, err := mime.ParseMediaType(raw)
	if err != nil {
		ct = raw
	}
	switch {
	case strings.HasPrefix(ct, "image/"):
		return "image"
	case strings.HasPrefix(ct, "audio/"):
		return "audio"
	case strings.HasPrefix(ct, "video/"):
		return "video"
	case ct == "application/pdf", ct == "application/epub+zip":
		return "document"
	default:
		return "document"
	}
}

func imageExt(ct string) string {
	switch ct {
	case "image/jpeg":
		return ".jpg"
	case "image/png":
		return ".png"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	}
	return ""
}

func sanitizeFilename(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	var b strings.Builder
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	out := strings.Trim(b.String(), ".")
	if len(out) > 120 {
		// A crafted extension can be longer than the whole limit, which used to
		// make the slice bound negative and panic the request.
		ext := filepath.Ext(out)
		if len(ext) >= 120 {
			return out[:120]
		}
		out = out[:120-len(ext)] + ext
	}
	return out
}

func contentDisposition(name string, attachment bool) string {
	disp := "inline"
	if attachment {
		disp = "attachment"
	}
	quoted := strings.ReplaceAll(name, `"`, "")
	return fmt.Sprintf(`%s; filename="%s"`, disp, quoted)
}
