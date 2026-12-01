// Package articles implements draft and publication state transitions.
package articles

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jamespig/james-burrow/internal/auth"
)

var ErrNotFound = errors.New("article not found")
var ErrConflict = errors.New("article conflict")
var ErrInvalid = errors.New("invalid article")
var ErrUnauthorized = errors.New("authentication required")
var ErrForbidden = errors.New("administrator required")

type ValidationError struct{ Fields map[string]string }

func (e *ValidationError) Error() string { return "article validation failed" }

var slugPattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
var idPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

type Service struct{ Pool *pgxpool.Pool }
type Draft struct {
	Title    string   `json:"title"`
	Summary  string   `json:"summary"`
	Slug     string   `json:"slug"`
	Category string   `json:"category"`
	Body     string   `json:"body_markdown"`
	CoverURL string   `json:"cover_url"`
	Tags     []string `json:"tags"`
}
type Article struct {
	ID               string     `json:"id"`
	AuthorID         string     `json:"author_id"`
	Slug             *string    `json:"slug"`
	Revision         int64      `json:"revision"`
	IsPublished      bool       `json:"is_published"`
	FirstPublishedAt *time.Time `json:"first_published_at"`
	LastPublishedAt  *time.Time `json:"last_published_at"`
	Draft            *Draft     `json:"draft,omitempty"`
	Published        *Draft     `json:"published,omitempty"`
}
type PublicArticle struct {
	Slug             string    `json:"slug"`
	Title            string    `json:"title"`
	Summary          string    `json:"summary"`
	Category         string    `json:"category"`
	Body             string    `json:"body_markdown,omitempty"`
	CoverURL         string    `json:"cover_url,omitempty"`
	Tags             []string  `json:"tags"`
	FirstPublishedAt time.Time `json:"first_published_at"`
	LastPublishedAt  time.Time `json:"last_published_at"`
}

func newID() (string, error) {
	b := make([]byte, 16)
	if _, e := rand.Read(b); e != nil {
		return "", e
	}
	b[6] = (b[6] & 15) | 64
	b[8] = (b[8] & 63) | 128
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:]), nil
}
func validID(id string) bool {
	return idPattern.MatchString(id)
}
func cleanDraft(d Draft) (Draft, error) {
	for _, v := range []string{d.Title, d.Summary, d.Slug, d.Category, d.Body, d.CoverURL} {
		if !utf8.ValidString(v) {
			return d, ErrInvalid
		}
	}
	if len(d.Title) > 500 || len(d.Summary) > 5000 || len(d.Slug) > 200 || len(d.Category) > 200 || len(d.Body) > 1000000 || len(d.CoverURL) > 2048 || len(d.Tags) > 50 {
		return d, ErrInvalid
	}
	d.Title = strings.TrimSpace(d.Title)
	d.Summary = strings.TrimSpace(d.Summary)
	d.Slug = strings.TrimSpace(d.Slug)
	d.Category = strings.TrimSpace(d.Category)
	d.CoverURL = strings.TrimSpace(d.CoverURL)
	tags := make(map[string]bool)
	for _, tag := range d.Tags {
		if !utf8.ValidString(tag) {
			return d, ErrInvalid
		}
		tag = strings.TrimSpace(tag)
		if len(tag) > 100 {
			return d, ErrInvalid
		}
		if tag != "" {
			tags[tag] = true
		}
	}
	d.Tags = make([]string, 0, len(tags))
	for tag := range tags {
		d.Tags = append(d.Tags, tag)
	}
	sort.Strings(d.Tags)
	return d, nil
}
func validatePublish(d Draft) error {
	fields := map[string]string{}
	if d.Title == "" {
		fields["title"] = "Required."
	}
	if d.Summary == "" {
		fields["summary"] = "Required."
	}
	if d.Category == "" {
		fields["category"] = "Required."
	}
	if strings.TrimSpace(d.Body) == "" {
		fields["body_markdown"] = "Required."
	}
	if !slugPattern.MatchString(d.Slug) {
		fields["slug"] = "Use lowercase letters, digits and single hyphens."
	}
	if d.CoverURL != "" {
		u, e := url.Parse(d.CoverURL)
		if e != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
			fields["cover_url"] = "Use an HTTPS URL."
		}
	}
	if len(fields) > 0 {
		return &ValidationError{Fields: fields}
	}
	return nil
}

func insertVersion(ctx context.Context, tx pgx.Tx, articleID string, d Draft) (string, error) {
	id, e := newID()
	if e != nil {
		return "", e
	}
	_, e = tx.Exec(ctx, `INSERT INTO article_versions(id,article_id,title,summary,draft_slug,category,body_markdown,cover_url) VALUES($1,$2,$3,$4,$5,$6,$7,$8)`, id, articleID, d.Title, d.Summary, d.Slug, d.Category, d.Body, d.CoverURL)
	if e != nil {
		return "", e
	}
	for _, tag := range d.Tags {
		if _, e = tx.Exec(ctx, `INSERT INTO article_version_tags(version_id,tag) VALUES($1,$2)`, id, tag); e != nil {
			return "", e
		}
	}
	return id, nil
}

// lockAdmin revalidates and locks identity before writes. Recovery, refresh and logout
// also lock user before session, ensuring a completed revocation cannot be followed
// by a previously authorized article transaction committing.
func lockAdmin(ctx context.Context, tx pgx.Tx) error {
	p, ok := auth.PrincipalFromContext(ctx)
	if !ok || !validID(p.UserID) || !validID(p.SessionID) {
		return ErrUnauthorized
	}
	var role, status string
	var verified bool
	err := tx.QueryRow(ctx, `SELECT role,status,email_verified_at IS NOT NULL FROM users WHERE id=$1 FOR SHARE`, p.UserID).Scan(&role, &status, &verified)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrUnauthorized
	}
	if err != nil {
		return err
	}
	if status != "active" || !verified {
		return ErrUnauthorized
	}
	if role != "admin" {
		return ErrForbidden
	}
	var valid bool
	err = tx.QueryRow(ctx, `SELECT revoked_at IS NULL AND expires_at>clock_timestamp() FROM sessions WHERE id=$1 AND user_id=$2 FOR SHARE`, p.SessionID, p.UserID).Scan(&valid)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrUnauthorized
	}
	if err != nil {
		return err
	}
	if !valid {
		return ErrUnauthorized
	}
	return nil
}
func (s *Service) Create(ctx context.Context, d Draft) (string, error) {
	principal, ok := auth.PrincipalFromContext(ctx)
	if !ok || !validID(principal.UserID) {
		return "", ErrUnauthorized
	}
	author := principal.UserID
	d, e := cleanDraft(d)
	if e != nil {
		return "", e
	}
	id, e := newID()
	if e != nil {
		return "", e
	}
	tx, e := s.Pool.Begin(ctx)
	if e != nil {
		return "", e
	}
	defer tx.Rollback(ctx)
	if e = lockAdmin(ctx, tx); e != nil {
		return "", e
	}
	if _, e = tx.Exec(ctx, `INSERT INTO articles(id,author_id) VALUES($1,$2)`, id, author); e != nil {
		return "", e
	}
	vid, e := insertVersion(ctx, tx, id, d)
	if e != nil {
		return "", e
	}
	if _, e = tx.Exec(ctx, `UPDATE articles SET draft_version_id=$2,revision=1 WHERE id=$1`, id, vid); e != nil {
		return "", e
	}
	if e = tx.Commit(ctx); e != nil {
		return "", e
	}
	return id, nil
}
func loadVersion(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, id string) (*Draft, error) {
	var d Draft
	err := q.QueryRow(ctx, `SELECT coalesce(title,''),coalesce(summary,''),coalesce(draft_slug,''),coalesce(category,''),coalesce(body_markdown,''),coalesce(cover_url,'') FROM article_versions WHERE id=$1`, id).Scan(&d.Title, &d.Summary, &d.Slug, &d.Category, &d.Body, &d.CoverURL)
	if err != nil {
		return nil, err
	}
	rows, err := q.Query(ctx, `SELECT tag FROM article_version_tags WHERE version_id=$1 ORDER BY tag`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	d.Tags = []string{}
	for rows.Next() {
		var tag string
		if err = rows.Scan(&tag); err != nil {
			return nil, err
		}
		d.Tags = append(d.Tags, tag)
	}
	if rows.Err() != nil {
		return nil, rows.Err()
	}
	return &d, nil
}
func (s *Service) Get(ctx context.Context, id string) (Article, error) {
	var a Article
	if !validID(id) {
		return a, ErrNotFound
	}
	var draft, published *string
	e := s.Pool.QueryRow(ctx, `SELECT id::text,author_id::text,slug,revision,is_published,first_published_at,last_published_at,draft_version_id::text,published_version_id::text FROM articles WHERE id=$1`, id).Scan(&a.ID, &a.AuthorID, &a.Slug, &a.Revision, &a.IsPublished, &a.FirstPublishedAt, &a.LastPublishedAt, &draft, &published)
	if errors.Is(e, pgx.ErrNoRows) {
		return a, ErrNotFound
	}
	if e != nil {
		return a, e
	}
	if draft != nil {
		a.Draft, e = loadVersion(ctx, s.Pool, *draft)
		if e != nil {
			return a, e
		}
	}
	if published != nil {
		a.Published, e = loadVersion(ctx, s.Pool, *published)
	}
	return a, e
}
func (s *Service) List(ctx context.Context, limit, offset int) ([]Article, error) {
	if limit < 1 || limit > 100 || offset < 0 || offset > 1000000 {
		return nil, ErrInvalid
	}
	rows, e := s.Pool.Query(ctx, `SELECT id::text,author_id::text,slug,revision,is_published,first_published_at,last_published_at FROM articles ORDER BY updated_at DESC,id DESC LIMIT $1 OFFSET $2`, limit, offset)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Article{}
	for rows.Next() {
		var a Article
		if e = rows.Scan(&a.ID, &a.AuthorID, &a.Slug, &a.Revision, &a.IsPublished, &a.FirstPublishedAt, &a.LastPublishedAt); e != nil {
			return nil, e
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
func lockArticle(ctx context.Context, tx pgx.Tx, id string, expected int64) (*string, *string, *string, bool, error) {
	if !validID(id) {
		return nil, nil, nil, false, ErrNotFound
	}
	var slug, draft, published *string
	var revision int64
	var isPublished bool
	e := tx.QueryRow(ctx, `SELECT slug,draft_version_id::text,published_version_id::text,revision,is_published FROM articles WHERE id=$1 FOR UPDATE`, id).Scan(&slug, &draft, &published, &revision, &isPublished)
	if errors.Is(e, pgx.ErrNoRows) {
		return nil, nil, nil, false, ErrNotFound
	}
	if e != nil {
		return nil, nil, nil, false, e
	}
	if revision != expected {
		return nil, nil, nil, false, ErrConflict
	}
	return slug, draft, published, isPublished, nil
}
func (s *Service) Save(ctx context.Context, id string, revision int64, d Draft) error {
	d, e := cleanDraft(d)
	if e != nil {
		return e
	}
	tx, e := s.Pool.Begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(ctx)
	if e = lockAdmin(ctx, tx); e != nil {
		return e
	}
	slug, _, _, _, e := lockArticle(ctx, tx, id, revision)
	if e != nil {
		return e
	}
	if slug != nil && d.Slug != "" && d.Slug != *slug {
		return ErrConflict
	}
	if slug != nil {
		d.Slug = *slug
	}
	vid, e := insertVersion(ctx, tx, id, d)
	if e != nil {
		return e
	}
	if _, e = tx.Exec(ctx, `UPDATE articles SET draft_version_id=$2,revision=revision+1,updated_at=now() WHERE id=$1`, id, vid); e != nil {
		return e
	}
	return tx.Commit(ctx)
}
func (s *Service) Publish(ctx context.Context, id string, revision int64) error {
	tx, e := s.Pool.Begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(ctx)
	if e = lockAdmin(ctx, tx); e != nil {
		return e
	}
	slug, draft, published, isPublished, e := lockArticle(ctx, tx, id, revision)
	if e != nil {
		return e
	}
	if draft == nil {
		if published == nil || isPublished {
			return ErrConflict
		}
		_, e = tx.Exec(ctx, `UPDATE articles SET is_published=true,last_published_at=now(),updated_at=now(),revision=revision+1 WHERE id=$1`, id)
	} else {
		d, err := loadVersion(ctx, tx, *draft)
		if err != nil {
			return err
		}
		if slug != nil {
			d.Slug = *slug
		}
		if err = validatePublish(*d); err != nil {
			return err
		}
		_, e = tx.Exec(ctx, `UPDATE articles SET slug=coalesce(slug,$3),first_published_at=coalesce(first_published_at,now()),last_published_at=now(),published_version_id=$2,draft_version_id=NULL,is_published=true,updated_at=now(),revision=revision+1 WHERE id=$1`, id, *draft, d.Slug)
	}
	if e != nil {
		var pg *pgconn.PgError
		if errors.As(e, &pg) && pg.Code == "23505" {
			return ErrConflict
		}
		return e
	}
	return tx.Commit(ctx)
}
func (s *Service) Unpublish(ctx context.Context, id string, revision int64) error {
	tx, e := s.Pool.Begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(ctx)
	if e = lockAdmin(ctx, tx); e != nil {
		return e
	}
	_, _, _, published, e := lockArticle(ctx, tx, id, revision)
	if e != nil {
		return e
	}
	if !published {
		return ErrConflict
	}
	if _, e = tx.Exec(ctx, `UPDATE articles SET is_published=false,updated_at=now(),revision=revision+1 WHERE id=$1`, id); e != nil {
		return e
	}
	return tx.Commit(ctx)
}
func (s *Service) PublicBySlug(ctx context.Context, slug string) (PublicArticle, error) {
	var p PublicArticle
	if len(slug) > 200 || !slugPattern.MatchString(slug) {
		return p, ErrNotFound
	}
	e := s.Pool.QueryRow(ctx, `SELECT a.slug,a.first_published_at,a.last_published_at,coalesce(v.title,''),coalesce(v.summary,''),coalesce(v.category,''),coalesce(v.body_markdown,''),coalesce(v.cover_url,''),ARRAY(SELECT tag FROM article_version_tags WHERE version_id=v.id ORDER BY tag) FROM articles a JOIN article_versions v ON v.id=a.published_version_id AND v.article_id=a.id WHERE a.slug=$1 AND a.is_published`, slug).Scan(&p.Slug, &p.FirstPublishedAt, &p.LastPublishedAt, &p.Title, &p.Summary, &p.Category, &p.Body, &p.CoverURL, &p.Tags)
	if errors.Is(e, pgx.ErrNoRows) {
		return p, ErrNotFound
	}
	return p, e
}

func (s *Service) PublicList(ctx context.Context, limit, offset int) ([]PublicArticle, error) {
	if limit < 1 || limit > 100 || offset < 0 || offset > 1000000 {
		return nil, ErrInvalid
	}
	rows, e := s.Pool.Query(ctx, `SELECT a.slug,a.first_published_at,a.last_published_at,v.title,v.summary,v.category,v.cover_url,ARRAY(SELECT tag FROM article_version_tags WHERE version_id=v.id ORDER BY tag) FROM articles a JOIN article_versions v ON v.id=a.published_version_id AND v.article_id=a.id WHERE a.is_published ORDER BY a.first_published_at DESC,a.id DESC LIMIT $1 OFFSET $2`, limit, offset)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	result := []PublicArticle{}
	for rows.Next() {
		var p PublicArticle
		var title, summary, category, cover *string
		if e = rows.Scan(&p.Slug, &p.FirstPublishedAt, &p.LastPublishedAt, &title, &summary, &category, &cover, &p.Tags); e != nil {
			return nil, e
		}
		if title != nil {
			p.Title = *title
		}
		if summary != nil {
			p.Summary = *summary
		}
		if category != nil {
			p.Category = *category
		}
		if cover != nil {
			p.CoverURL = *cover
		}
		result = append(result, p)
	}
	return result, rows.Err()
}
