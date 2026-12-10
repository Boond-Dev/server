package httpapi

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/boond-dev/server/internal/archive"
)

// The exact tags github.com serves for a repository page (verified against the
// live page). The official Raindrop client stores the title without the "GitHub - "
// prefix / "· GitHub" suffix and the description without the "- owner/repo" tail;
// a bookmark saved with only a title must pick the description up from here.
const githubRepoHTML = `<html><head>
<title>GitHub - Xenyph/gamepad-display: Lightweight, customizable controller input overlay for OBS. Transparent background, made for pro players and content creators. · GitHub</title>
<meta name="description" content="Lightweight, customizable controller input overlay for OBS. Transparent background, made for pro players and content creators. - Xenyph/gamepad-display">
<meta name="twitter:image" content="https://repository-images.githubusercontent.com/1454455652/8e5992a4-da20-4be9-8a66-0768aedb85e1" />
<meta name="twitter:card" content="summary_large_image" />
<meta name="twitter:title" content="GitHub - Xenyph/gamepad-display: Lightweight, customizable controller input overlay for OBS. Transparent background, made for pro players and content creators." />
<meta name="twitter:description" content="Lightweight, customizable controller input overlay for OBS. Transparent background, made for pro players and content creators. - Xenyph/gamepad-display" />
<meta property="og:image" content="https://repository-images.githubusercontent.com/1454455652/8e5992a4-da20-4be9-8a66-0768aedb85e1" />
<meta property="og:site_name" content="GitHub" />
<meta property="og:type" content="object" />
<meta property="og:title" content="GitHub - Xenyph/gamepad-display: Lightweight, customizable controller input overlay for OBS. Transparent background, made for pro players and content creators." />
<meta property="og:url" content="https://github.com/Xenyph/gamepad-display" />
<meta property="og:description" content="Lightweight, customizable controller input overlay for OBS. Transparent background, made for pro players and content creators. - Xenyph/gamepad-display" />
</head><body></body></html>`

const wantDesc = "Lightweight, customizable controller input overlay for OBS. Transparent background, made for pro players and content creators."

func TestParsePageMetadataGitHubRepo(t *testing.T) {
	meta := parsePageMetadata([]byte(githubRepoHTML), "https://github.com/Xenyph/gamepad-display")

	if want := "Xenyph/gamepad-display: " + wantDesc; meta.Title != want {
		t.Fatalf("title=%q want=%q", meta.Title, want)
	}
	if meta.Excerpt != wantDesc {
		t.Fatalf("excerpt=%q want=%q", meta.Excerpt, wantDesc)
	}
	if len(meta.Media) == 0 || !strings.Contains(meta.Media[0].Link, "repository-images.githubusercontent.com") {
		t.Fatalf("media=%+v", meta.Media)
	}
	if meta.Canonical != "https://github.com/Xenyph/gamepad-display" {
		t.Fatalf("canonical=%q", meta.Canonical)
	}
}

func TestParsePageMetadataFallsBackAndTypes(t *testing.T) {
	// No OpenGraph at all: plain meta description plus <title>.
	plain := `<html><head><title>Plain page · Example</title>
<meta name="description" content="A plain description"></head><body></body></html>`
	meta := parsePageMetadata([]byte(plain), "https://example.com/x")
	if meta.Title != "Plain page" {
		t.Fatalf("title=%q", meta.Title)
	}
	if meta.Excerpt != "A plain description" {
		t.Fatalf("excerpt=%q", meta.Excerpt)
	}

	// JSON-LD only.
	ld := `<html><head><script type="application/ld+json">
{"@context":"https://schema.org","@type":"NewsArticle","headline":"LD headline","description":"LD description"}
</script></head><body></body></html>`
	meta = parsePageMetadata([]byte(ld), "https://example.com/a")
	if meta.Title != "LD headline" || meta.Excerpt != "LD description" || meta.Type != "article" {
		t.Fatalf("json-ld: %+v", meta)
	}

	// og:type drives the item type.
	video := `<html><head><meta property="og:type" content="video.movie">
<meta property="og:title" content="A film"></head></html>`
	if got := parsePageMetadata([]byte(video), "https://example.com/v"); got.Type != "video" {
		t.Fatalf("video type=%q", got.Type)
	}
}

func TestCleanExcerptDropsSiteTail(t *testing.T) {
	title := "owner/repo: something useful"
	if got := cleanExcerpt("something useful - owner/repo", title); got != "something useful" {
		t.Fatalf("got %q", got)
	}
	// A tail the title does not contain is meaningful and must survive.
	if got := cleanExcerpt("part one - part two", title); got != "part one - part two" {
		t.Fatalf("dropped a meaningful tail: %q", got)
	}
	// An excerpt identical to the title is not a description.
	if got := cleanExcerpt(title, title); got != "" {
		t.Fatalf("got %q", got)
	}
}

// Live check: the parser must produce a description for the reference URL. Skipped
// when the sandbox has no outbound network.
func TestParsePageMetadataLiveGitHub(t *testing.T) {
	if testing.Short() {
		t.Skip("network test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	body, contentType, err := archive.Fetch(ctx, "https://github.com/Xenyph/gamepad-display", maxMetadataBody, 15*time.Second)
	if err != nil || len(body) == 0 {
		t.Skipf("cannot reach github.com: %v", err)
	}
	if !isHTMLContentType(contentType) {
		t.Skipf("unexpected content type %q", contentType)
	}
	meta := parsePageMetadata(body, "https://github.com/Xenyph/gamepad-display")
	if meta.Excerpt == "" {
		t.Fatalf("live page produced no description: %+v", meta)
	}
	if strings.HasPrefix(meta.Title, "GitHub - ") || strings.HasSuffix(meta.Title, "· GitHub") {
		t.Fatalf("live title not cleaned: %q", meta.Title)
	}
	if !strings.Contains(meta.Excerpt, "controller input overlay") {
		t.Fatalf("live excerpt=%q", meta.Excerpt)
	}
	t.Logf("live title=%q excerpt=%q media=%d type=%q", meta.Title, meta.Excerpt, len(meta.Media), meta.Type)
}
