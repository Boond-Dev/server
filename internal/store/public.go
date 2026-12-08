package store

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/boond-dev/server/internal/domain"
	"github.com/jackc/pgx/v5"
)

type PublicOwner struct {
	ID       int64  `json:"_id"`
	Name     string `json:"name"`
	FullName string `json:"fullName"`
	Avatar   string `json:"avatar,omitempty"`
	EmailMD5 string `json:"-"`
}

type PublicNode struct {
	ID     int64  `json:"_id"`
	Title  string `json:"title"`
	Slug   string `json:"slug"`
	Count  int    `json:"count"`
	Public bool   `json:"public"`
}

type PublicItem struct {
	ID      int64          `json:"_id"`
	Title   string         `json:"title"`
	Excerpt string         `json:"excerpt"`
	Link    string         `json:"link"`
	Domain  string         `json:"domain"`
	Type    string         `json:"type"`
	Cover   string         `json:"cover,omitempty"`
	Media   []domain.Media `json:"media"`
	Tags    []string       `json:"tags"`
	Created domain.Time    `json:"created"`
	Broken  bool           `json:"broken"`
}

type PublicCollectionData struct {
	ID          int64        `json:"_id"`
	Title       string       `json:"title"`
	Description string       `json:"description"`
	Slug        string       `json:"slug"`
	Count       int          `json:"count"`
	Public      bool         `json:"public"`
	View        string       `json:"view"`
	Color       string       `json:"color"`
	Cover       []string     `json:"cover"`
	Created     domain.Time  `json:"created"`
	LastUpdate  domain.Time  `json:"lastUpdate"`
	Owner       PublicOwner  `json:"user"`
	Tree        []PublicNode `json:"tree"`
	Items       []PublicItem `json:"items"`
	Total       int          `json:"total"`
	Page        int          `json:"page"`
	Perpage     int          `json:"perpage"`
	Tags        []string     `json:"tags"`
	BaseURL     string       `json:"-"`
	Username    string       `json:"-"`
	Canonical   string       `json:"-"`
	Embed       bool         `json:"-"`
}

type SitemapEntry struct {
	Username string
	Slug     string
	ID       int64
}

func (s *Store) SitemapEntries(ctx context.Context, limit int) ([]SitemapEntry, error) {
	if limit <= 0 || limit > 50000 {
		limit = 50000
	}
	rows, err := s.DB.Query(ctx, `WITH RECURSIVE public_tree AS (
		SELECT c.id, c.owner_id, c.slug FROM collections c
		JOIN users u ON u.id=c.owner_id
		WHERE c.public AND u.email_confirmed AND u.deleted_at IS NULL
		UNION
		SELECT c.id, c.owner_id, c.slug FROM collections c
		JOIN public_tree p ON c.parent_id=p.id
	)
	SELECT u.username::text, p.slug, p.id FROM public_tree p JOIN users u ON u.id=p.owner_id
	ORDER BY p.id LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SitemapEntry{}
	for rows.Next() {
		var e SitemapEntry
		if err := rows.Scan(&e.Username, &e.Slug, &e.ID); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) FindPublicCollection(ctx context.Context, username, slugOrID string) (*PublicCollectionData, error) {
	var owner PublicOwner
	var confirmed bool
	err := s.DB.QueryRow(ctx, `SELECT id, username::text, full_name, coalesce(avatar,''), email_md5, email_confirmed
		FROM users WHERE username=$1 AND deleted_at IS NULL`, username).
		Scan(&owner.ID, &owner.Name, &owner.FullName, &owner.Avatar, &owner.EmailMD5, &confirmed)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.NotFound("public collection not found")
	}
	if err != nil {
		return nil, err
	}
	if !confirmed {
		return nil, domain.NotFound("public collection not found")
	}
	var c domain.Collection
	var cover []byte
	var parent *int64
	lookup := func(id int64) error {
		return s.DB.QueryRow(ctx, `SELECT id, owner_id, parent_id, title, description, slug, public,
			expanded, view, sort, color, cover, count, created_at, updated_at
			FROM collections WHERE owner_id=$1 AND id=$2`, owner.ID, id).
			Scan(&c.ID, &c.User.ID, &parent, &c.Title, &c.Description, &c.Slug, &c.Public,
				&c.Expanded, &c.View, &c.Sort, &c.Color, &cover, &c.Count, &c.Created, &c.LastUpdate)
	}
	lookupSlug := func(slug string) error {
		return s.DB.QueryRow(ctx, `SELECT id, owner_id, parent_id, title, description, slug, public,
			expanded, view, sort, color, cover, count, created_at, updated_at
			FROM collections WHERE owner_id=$1 AND slug=$2`, owner.ID, slug).
			Scan(&c.ID, &c.User.ID, &parent, &c.Title, &c.Description, &c.Slug, &c.Public,
				&c.Expanded, &c.View, &c.Sort, &c.Color, &cover, &c.Count, &c.Created, &c.LastUpdate)
	}
	id := trailingID(slugOrID)
	if id > 0 {
		err = lookup(id)
		if errors.Is(err, pgx.ErrNoRows) {
			err = lookupSlug(slugOrID)
		}
	} else {
		err = lookupSlug(slugOrID)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.NotFound("public collection not found")
	}
	if err != nil {
		return nil, err
	}
	if !c.Public {
		var accessible bool
		if err := s.DB.QueryRow(ctx, `WITH RECURSIVE ancestors AS (
			SELECT id, parent_id, public FROM collections WHERE id=$1
			UNION ALL SELECT c.id,c.parent_id,c.public FROM collections c
			JOIN ancestors a ON c.id=a.parent_id
		) SELECT EXISTS(SELECT 1 FROM ancestors WHERE public)`, c.ID).Scan(&accessible); err != nil {
			return nil, err
		}
		if !accessible {
			return nil, domain.NotFound("public collection not found")
		}
	}
	if len(cover) > 0 {
		_ = json.Unmarshal(cover, &c.Cover)
	}
	if c.Cover == nil {
		c.Cover = []string{}
	}
	out := &PublicCollectionData{
		ID: c.ID, Title: c.Title, Description: c.Description, Slug: c.Slug, Count: c.Count,
		Public: c.Public, View: c.View, Color: c.Color, Cover: c.Cover,
		Created: c.Created, LastUpdate: c.LastUpdate, Owner: owner,
		Page: 0, Perpage: 30, Tree: []PublicNode{}, Items: []PublicItem{}, Tags: []string{},
	}
	if err := s.loadPublicTree(ctx, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Store) loadPublicTree(ctx context.Context, data *PublicCollectionData) error {
	rows, err := s.DB.Query(ctx, `WITH RECURSIVE tree AS (
		SELECT id, parent_id, title, slug, count, public FROM collections
		WHERE id=$1 AND owner_id=$2
		UNION ALL SELECT c.id, c.parent_id, c.title, c.slug, c.count, c.public
		FROM collections c JOIN tree t ON c.parent_id=t.id WHERE c.owner_id=$2
	) SELECT id, title, slug, count, public FROM tree ORDER BY parent_id NULLS FIRST, id`, data.ID, data.Owner.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var n PublicNode
		if err := rows.Scan(&n.ID, &n.Title, &n.Slug, &n.Count, &n.Public); err != nil {
			return err
		}
		data.Tree = append(data.Tree, n)
	}
	return rows.Err()
}

func (s *Store) PublicItems(ctx context.Context, data *PublicCollectionData, page, perpage int, sort, search string) error {
	if page < 0 {
		page = 0
	}
	if perpage <= 0 {
		perpage = 30
	}
	if perpage > 50 {
		perpage = 50
	}
	data.Page = page
	data.Perpage = perpage
	args := []any{data.ID, data.Owner.ID}
	where := `r.deleted_at IS NULL AND r.collection_id <> -99
		AND r.collection_id IN (WITH RECURSIVE tree AS (
			SELECT id FROM collections WHERE id=$1 AND owner_id=$2
			UNION ALL SELECT c.id FROM collections c JOIN tree t ON c.parent_id=t.id WHERE c.owner_id=$2
		) SELECT id FROM tree)`
	if search != "" {
		clause, sargs, err := buildSearch(search)
		if err != nil {
			return err
		}
		where += " AND " + clause
		args = append(args, sargs...)
	}
	var numbered string
	numbered, args = numberPlaceholders(where, args)
	if err := s.DB.QueryRow(ctx, `SELECT count(*) FROM raindrops r WHERE `+numbered, args...).Scan(&data.Total); err != nil {
		return err
	}
	limit := addArg(&args, perpage)
	offset := addArg(&args, pageOffset(page, perpage))
	rows, err := s.DB.Query(ctx, `SELECT r.id, r.title, r.excerpt, r.link, r.domain, r.type,
		coalesce(r.cover,''), r.media, r.broken, r.created_at FROM raindrops r
		WHERE `+numbered+` ORDER BY `+orderClause(sort)+` LIMIT `+limit+` OFFSET `+offset, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var it PublicItem
		var media []byte
		if err := rows.Scan(&it.ID, &it.Title, &it.Excerpt, &it.Link, &it.Domain, &it.Type,
			&it.Cover, &media, &it.Broken, &it.Created); err != nil {
			return err
		}
		if len(media) > 0 {
			_ = json.Unmarshal(media, &it.Media)
		}
		if it.Media == nil {
			it.Media = []domain.Media{}
		}
		data.Items = append(data.Items, it)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for i := range data.Items {
		tags, err := s.publicTags(ctx, data.Items[i].ID)
		if err != nil {
			return err
		}
		data.Items[i].Tags = tags
	}
	return nil
}

func (s *Store) publicTags(ctx context.Context, raindropID int64) ([]string, error) {
	rows, err := s.DB.Query(ctx, `SELECT t.display_name FROM raindrop_tags rt
		JOIN tags t ON t.id=rt.tag_id WHERE rt.raindrop_id=$1 ORDER BY lower(t.display_name)`, raindropID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func trailingID(s string) int64 {
	i := strings.LastIndex(s, "-")
	if i < 0 || i == len(s)-1 {
		return 0
	}
	id, err := strconv.ParseInt(s[i+1:], 10, 64)
	if err != nil {
		return 0
	}
	return id
}
