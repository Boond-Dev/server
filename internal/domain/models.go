package domain

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"strconv"
	"time"
)

// Time is the wire timestamp type: RFC 3339 UTC with exactly three fractional
// digits. It also scans PostgreSQL timestamptz values.
type Time struct{ time.Time }

func NewTime(t time.Time) Time { return Time{Time: t.UTC()} }

func (t Time) MarshalJSON() ([]byte, error) {
	if t.IsZero() {
		return []byte("null"), nil
	}
	return []byte(strconv.Quote(t.UTC().Format("2006-01-02T15:04:05.000Z"))), nil
}

func (t *Time) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		t.Time = time.Time{}
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	parsed, err := ParseTime(s)
	if err != nil {
		return err
	}
	t.Time = parsed
	return nil
}

func (t *Time) Scan(v any) error {
	if v == nil {
		t.Time = time.Time{}
		return nil
	}
	switch x := v.(type) {
	case time.Time:
		t.Time = x.UTC()
	case string:
		parsed, err := ParseTime(x)
		if err != nil {
			return err
		}
		t.Time = parsed
	default:
		return fmt.Errorf("cannot scan %T into Time", v)
	}
	return nil
}

func (t Time) Value() (driver.Value, error) {
	if t.IsZero() {
		return nil, nil
	}
	return t.UTC(), nil
}

func ParseTime(s string) (time.Time, error) {
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05.000Z", "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), nil
		}
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		if len(s) >= 13 {
			return time.UnixMilli(n).UTC(), nil
		}
		return time.Unix(n, 0).UTC(), nil
	}
	return time.Time{}, fmt.Errorf("invalid timestamp %q", s)
}

type Ref struct {
	ID int64 `json:"$id"`
}

type StringRef struct {
	ID string `json:"$id"`
}

type User struct {
	ID             int64          `json:"_id"`
	Admin          bool           `json:"admin"`
	Name           string         `json:"name"`
	FullName       string         `json:"fullName"`
	Email          string         `json:"email,omitempty"`
	EmailMD5       string         `json:"email_MD5"`
	EmailConfirmed bool           `json:"emailConfirmed"`
	Avatar         string         `json:"avatar,omitempty"`
	Password       bool           `json:"password"`
	PasswordHash   string         `json:"-"`
	Pro            bool           `json:"pro"`
	ProExpire      *Time          `json:"proExpire"`
	Registered     Time           `json:"registered"`
	LastUpdate     Time           `json:"lastUpdate"`
	Files          FileUsage      `json:"files"`
	Groups         []Group        `json:"groups"`
	Config         map[string]any `json:"config"`
	TFA            TFAState       `json:"tfa"`
	TOTPSecret     string         `json:"-"`
	TOTPPending    string         `json:"-"`
	RecoveryHashes []string       `json:"-"`
	Google         EnabledState   `json:"google"`
	Apple          EnabledState   `json:"apple"`
	Dropbox        EnabledState   `json:"dropbox"`
	GDrive         EnabledState   `json:"gdrive"`
	OneDrive       EnabledState   `json:"onedrive"`
}

type FileUsage struct {
	Used           int64 `json:"used"`
	Size           int64 `json:"size"`
	LastCheckPoint Time  `json:"lastCheckPoint"`
}

type TFAState struct {
	Enabled bool `json:"enabled"`
}

type EnabledState struct {
	Enabled bool `json:"enabled"`
}

type Group struct {
	ID          string  `json:"_id"`
	DBID        string  `json:"-"`
	Title       string  `json:"title"`
	Hidden      bool    `json:"hidden"`
	Sort        int     `json:"sort"`
	Collections []int64 `json:"collections"`
}

type Access struct {
	For       int64 `json:"for,omitempty"`
	Level     int   `json:"level"`
	Root      bool  `json:"root,omitempty"`
	Draggable bool  `json:"draggable"`
}

type Collection struct {
	ID            int64      `json:"_id"`
	Title         string     `json:"title"`
	Description   string     `json:"description"`
	Slug          string     `json:"slug"`
	Count         int        `json:"count"`
	Public        bool       `json:"public"`
	Expanded      bool       `json:"expanded"`
	View          string     `json:"view"`
	Sort          float64    `json:"sort"`
	Color         string     `json:"color"`
	Cover         []string   `json:"cover"`
	Created       Time       `json:"created"`
	LastUpdate    Time       `json:"lastUpdate"`
	Parent        *Ref       `json:"parent,omitempty"`
	ParentID      *int64     `json:"parentId"`
	User          Ref        `json:"user"`
	Access        Access     `json:"access"`
	Author        bool       `json:"author"`
	Collaborators *StringRef `json:"collaborators,omitempty"`
}

type Media struct {
	Link       string `json:"link"`
	Type       string `json:"type,omitempty"`
	Screenshot bool   `json:"screenshot,omitempty"`
	Width      int    `json:"width,omitempty"`
	Height     int    `json:"height,omitempty"`
}

type Cache struct {
	Status  string `json:"status"`
	Size    int64  `json:"size,omitempty"`
	Created *Time  `json:"created,omitempty"`
}

type File struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
	Type string `json:"type"`
	Key  string `json:"key,omitempty"`
}

type Reminder struct {
	Date *Time `json:"date,omitempty"`
}

type Highlight struct {
	ID          string          `json:"_id"`
	Text        string          `json:"text"`
	Note        string          `json:"note"`
	Color       string          `json:"color"`
	Position    json.RawMessage `json:"position,omitempty"`
	Created     Time            `json:"created"`
	LastUpdate  Time            `json:"lastUpdate,omitempty"`
	Title       string          `json:"title,omitempty"`
	Link        string          `json:"link,omitempty"`
	Tags        []string        `json:"tags,omitempty"`
	RaindropRef int64           `json:"raindropRef,omitempty"`
}

type CreatorRef struct {
	ID       int64  `json:"_id"`
	FullName string `json:"fullName"`
}

type Raindrop struct {
	ID           int64       `json:"_id"`
	Collection   Ref         `json:"collection"`
	CollectionID int64       `json:"collectionId"`
	CreatorID    int64       `json:"-"`
	Canonical    string      `json:"-"`
	DuplicateKey string      `json:"-"`
	TrashedFrom  int64       `json:"-"`
	Title        string      `json:"title"`
	Excerpt      string      `json:"excerpt"`
	Note         string      `json:"note"`
	Link         string      `json:"link"`
	Domain       string      `json:"domain"`
	Type         string      `json:"type"`
	Cover        string      `json:"cover,omitempty"`
	Media        []Media     `json:"media"`
	Tags         []string    `json:"tags"`
	Important    bool        `json:"important"`
	Broken       bool        `json:"broken"`
	Removed      bool        `json:"removed,omitempty"`
	Duplicate    *int64      `json:"duplicate,omitempty"`
	Cache        *Cache      `json:"cache,omitempty"`
	File         *File       `json:"file,omitempty"`
	Highlights   []Highlight `json:"highlights"`
	Reminder     *Reminder   `json:"reminder,omitempty"`
	Order        float64     `json:"order,omitempty"`
	Created      Time        `json:"created"`
	LastUpdate   Time        `json:"lastUpdate"`
	CreatorRef   *CreatorRef `json:"creatorRef,omitempty"`
	User         Ref         `json:"user"`
	HTML         string      `json:"html,omitempty"`
}

type StatsItem struct {
	ID    int64 `json:"_id"`
	Count int   `json:"count"`
}

type StatsMeta struct {
	Pro              bool      `json:"pro"`
	ID               int64     `json:"_id"`
	ChangedBookmarks Time      `json:"changedBookmarksDate"`
	Duplicates       StatsItem `json:"duplicates"`
	Broken           StatsItem `json:"broken"`
}

type Stats struct {
	Result bool        `json:"result"`
	Items  []StatsItem `json:"items"`
	Meta   StatsMeta   `json:"meta"`
}

type Backup struct {
	ID            string   `json:"_id"`
	Created       Time     `json:"created"`
	Status        string   `json:"status"`
	Formats       []string `json:"format"`
	Size          int64    `json:"size"`
	Error         string   `json:"error,omitempty"`
	Destination   string   `json:"destination,omitempty"`
	RemoteError   string   `json:"remoteError,omitempty"`
	RemoteUnknown bool     `json:"remoteUnknown,omitempty"`
	DeletePending bool     `json:"deletePending,omitempty"`
	Items         int      `json:"items"`
	Collections   int      `json:"collections"`
	Highlights    int      `json:"highlights"`
}

// UserS3Backup is a per-user S3-compatible backup destination. SecretKey is
// never serialized; the API only reports whether a secret is stored.
type UserS3Backup struct {
	UserID      int64  `json:"-"`
	Endpoint    string `json:"endpoint"`
	Region      string `json:"region"`
	Bucket      string `json:"bucket"`
	Prefix      string `json:"prefix"`
	AccessKey   string `json:"accessKey"`
	SecretKey   string `json:"-"`
	PathStyle   bool   `json:"pathStyle"`
	SSE         string `json:"sse"`
	Enabled     bool   `json:"enabled"`
	Created     *Time  `json:"created,omitempty"`
	Updated     *Time  `json:"updated,omitempty"`
	LastTestAt  *Time  `json:"lastTestAt,omitempty"`
	LastTestOK  *bool  `json:"lastTestOk,omitempty"`
	LastTestErr string `json:"lastTestError,omitempty"`
}

type OAuthClient struct {
	ID          string   `json:"_id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Site        string   `json:"site"`
	Icon        string   `json:"icon,omitempty"`
	Redirects   []string `json:"redirects"`
	Secret      string   `json:"secret,omitempty"`
	Created     Time     `json:"created"`
}

type OAuthConnection struct {
	ID          string   `json:"_id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Site        string   `json:"site"`
	Icon        string   `json:"icon,omitempty"`
	Redirects   []string `json:"redirects"`
	Created     Time     `json:"created"`
}

type TagCount struct {
	ID    string `json:"_id"`
	Count int    `json:"count"`
}

type Count struct {
	Count int `json:"count"`
}

type Filters struct {
	Result     bool       `json:"result"`
	Tags       []TagCount `json:"tags"`
	Types      []TagCount `json:"types"`
	Created    []TagCount `json:"created"`
	Lang       []TagCount `json:"lang"`
	Important  Count      `json:"important"`
	Notag      Count      `json:"notag"`
	Broken     Count      `json:"broken"`
	Duplicate  Count      `json:"duplicate"`
	Duplicates Count      `json:"duplicates"`
	Note       Count      `json:"note"`
	Highlights Count      `json:"highlights"`
	Reminder   Count      `json:"reminder"`
}

type Session struct {
	ID        string
	UserID    int64
	TokenHash []byte
	ExpiresAt time.Time
	RevokedAt *time.Time
}

type CollectionInput struct {
	Title       *string
	Description *string
	View        *string
	Public      *bool
	Expanded    *bool
	ParentID    *int64
	ParentSet   bool
	Sort        *float64
	Color       *string
	Cover       *[]string
	Slug        *string
}

type RaindropInput struct {
	Link         *string
	Title        *string
	Excerpt      *string
	Note         *string
	Type         *string
	Cover        *string
	Tags         *[]string
	Media        *[]Media
	Important    *bool
	CollectionID *int64
	Order        *float64
	Removed      *bool
	Reminder     *Reminder
	Created      *Time
	Highlights   []HighlightInput
	PlayParse    bool
}

type HighlightInput struct {
	ID       string          `json:"_id"`
	Text     *string         `json:"text"`
	Note     *string         `json:"note"`
	Color    *string         `json:"color"`
	Position json.RawMessage `json:"position"`
}
