package articles

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/jamespig/james-burrow/internal/auth"
	"github.com/jamespig/james-burrow/internal/password"
	"github.com/pressly/goose/v3"
)

func TestIntegrationArticleLifecycle(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL")
	}
	ctx := context.Background()
	db, e := sql.Open("pgx", dsn)
	if e != nil {
		t.Fatal("database open")
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	b := make([]byte, 8)
	if _, e = rand.Read(b); e != nil {
		t.Fatal(e)
	}
	schema := "jam21_api_" + hex.EncodeToString(b)
	if _, e = db.Exec(`CREATE SCHEMA ` + schema); e != nil {
		t.Fatal(e)
	}
	defer func() {
		if _, e := db.Exec(`DROP SCHEMA ` + schema + ` CASCADE`); e != nil {
			t.Error("schema cleanup failed")
		}
	}()
	if _, e = db.Exec(`SET search_path TO ` + schema); e != nil {
		t.Fatal(e)
	}
	if e = goose.SetDialect("postgres"); e != nil {
		t.Fatal(e)
	}
	if e = goose.Up(db, filepath.Join("..", "..", "migrations")); e != nil {
		t.Fatal(e)
	}
	cfg, e := pgxpool.ParseConfig(dsn)
	if e != nil {
		t.Fatal("database config")
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, e := pgxpool.NewWithConfig(ctx, cfg)
	if e != nil {
		t.Fatal("pool setup")
	}
	defer pool.Close()
	hash, e := password.Hash("integration-password-123")
	if e != nil {
		t.Fatal(e)
	}
	_, e = pool.Exec(ctx, `INSERT INTO users(id,email,display_name,email_verified_at,role) VALUES ('00000000-0000-4000-8000-000000000001','admin@example.test','Admin',now(),'admin'),('00000000-0000-4000-8000-000000000002','member@example.test','Member',now(),'member')`)
	if e != nil {
		t.Fatal(e)
	}
	_, e = pool.Exec(ctx, `INSERT INTO password_credentials(user_id,password_hash) VALUES ('00000000-0000-4000-8000-000000000001',$1),('00000000-0000-4000-8000-000000000002',$1)`, hash)
	if e != nil {
		t.Fatal(e)
	}
	key := base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("z", 32)))
	keys, _ := auth.NewKeys("test", key, "", "")
	authentication := &auth.Service{Pool: pool, Keys: keys}
	admin, e := authentication.Login(ctx, "admin@example.test", "integration-password-123")
	if e != nil {
		t.Fatal("admin login")
	}
	member, e := authentication.Login(ctx, "member@example.test", "integration-password-123")
	if e != nil {
		t.Fatal("member login")
	}
	ah := auth.Handler{Service: authentication}
	h := Handler{Service: &Service{Pool: pool}}
	mux := http.NewServeMux()
	mux.Handle("POST /admin/articles", ah.Protect(http.HandlerFunc(h.Create), true))
	mux.Handle("GET /admin/articles", ah.Protect(http.HandlerFunc(h.List), true))
	mux.Handle("GET /admin/articles/{id}", ah.Protect(http.HandlerFunc(h.Get), true))
	mux.Handle("PUT /admin/articles/{id}/draft", ah.Protect(http.HandlerFunc(h.Save), true))
	mux.Handle("POST /admin/articles/{id}/publish", ah.Protect(http.HandlerFunc(h.Publish), true))
	mux.Handle("POST /admin/articles/{id}/unpublish", ah.Protect(http.HandlerFunc(h.Unpublish), true))
	mux.HandleFunc("GET /articles", h.PublicList)
	mux.HandleFunc("GET /articles/{slug}", h.PublicGet)
	request := func(method, path, token string, body any) *httptest.ResponseRecorder {
		var data []byte
		if body != nil {
			data, _ = json.Marshal(body)
		}
		req := httptest.NewRequest(method, path, bytes.NewReader(data))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, req)
		return rr
	}
	if request("POST", "/admin/articles", "", Draft{}).Code != 401 || request("POST", "/admin/articles", member.AccessToken, Draft{}).Code != 403 {
		t.Fatal("authorization missing")
	}
	rr := request("POST", "/admin/articles", admin.AccessToken, Draft{CoverURL: "https://"})
	var a Article
	if rr.Code != 201 || json.Unmarshal(rr.Body.Bytes(), &a) != nil || a.Revision != 1 {
		t.Fatal("create incomplete draft failed")
	}
	id := a.ID
	createdDetails := request("GET", "/admin/articles/"+id, admin.AccessToken, nil)
	var persisted Article
	if createdDetails.Code != 200 || json.Unmarshal(createdDetails.Body.Bytes(), &persisted) != nil || persisted.AuthorID != "00000000-0000-4000-8000-000000000001" {
		t.Fatal("article author mismatch")
	}

	invalid := request("POST", "/admin/articles/"+id+"/publish", admin.AccessToken, map[string]any{"revision": 1})
	var validation struct {
		Error struct {
			Fields map[string]string `json:"fields"`
		} `json:"error"`
	}
	if invalid.Code != 400 || json.Unmarshal(invalid.Body.Bytes(), &validation) != nil || len(validation.Error.Fields) != 6 {
		t.Fatal("missing field errors")
	}

	first := Draft{Title: "First title", Summary: "Summary", Slug: "first-post", Category: "Go", Body: "First content", Tags: []string{"old"}}
	save := func(rev int64, d Draft) int {
		return request("PUT", "/admin/articles/"+id+"/draft", admin.AccessToken, map[string]any{"revision": rev, "draft": d}).Code
	}
	if save(1, first) != 200 || request("POST", "/admin/articles/"+id+"/publish", admin.AccessToken, map[string]any{"revision": 2}).Code != 200 {
		t.Fatal("first publication failed")
	}
	pub := func() *httptest.ResponseRecorder { return request("GET", "/articles/first-post", "", nil) }
	var visible PublicArticle
	rr = pub()
	if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &visible) != nil || visible.Body != "First content" || len(visible.Tags) != 1 || visible.Tags[0] != "old" {
		t.Fatal("published version wrong")
	}

	listing := request("GET", "/articles?limit=1&offset=0", "", nil)
	var listed struct {
		Articles []PublicArticle `json:"articles"`
	}
	if listing.Code != 200 || json.Unmarshal(listing.Body.Bytes(), &listed) != nil || len(listed.Articles) != 1 || len(listed.Articles[0].Tags) != 1 || listed.Articles[0].Tags[0] != "old" {
		t.Fatal("public list tags incorrect")
	}
	if request("GET", "/admin/articles?limit=0", admin.AccessToken, nil).Code != 400 {
		t.Fatal("invalid pagination accepted")
	}
	second := first
	second.Body = "Updated content"
	second.Tags = []string{"new"}
	if save(3, second) != 200 {
		t.Fatal("draft update failed")
	}
	rr = pub()
	if json.Unmarshal(rr.Body.Bytes(), &visible) != nil || visible.Body != "First content" || visible.Tags[0] != "old" {
		t.Fatal("draft leaked")
	}
	if save(3, second) != 409 {
		t.Fatal("stale revision accepted")
	}
	second.Slug = "changed"
	if save(4, second) != 409 {
		t.Fatal("slug changed")
	}
	second.Slug = "first-post"
	if request("POST", "/admin/articles/"+id+"/unpublish", admin.AccessToken, map[string]any{"revision": 4}).Code != 200 || pub().Code != 404 {
		t.Fatal("unpublish failed")
	}

	hiddenList := request("GET", "/articles", "", nil)
	var hidden struct {
		Articles []PublicArticle `json:"articles"`
	}
	if json.Unmarshal(hiddenList.Body.Bytes(), &hidden) != nil || len(hidden.Articles) != 0 {
		t.Fatal("unpublished article appeared in list")
	}
	if request("POST", "/admin/articles/"+id+"/publish", admin.AccessToken, map[string]any{"revision": 5}).Code != 200 {
		t.Fatal("draft republish failed")
	}
	rr = pub()
	if json.Unmarshal(rr.Body.Bytes(), &visible) != nil || visible.Body != "Updated content" || visible.Tags[0] != "new" {
		t.Fatal("draft republish wrong")
	}
	if request("POST", "/admin/articles/"+id+"/unpublish", admin.AccessToken, map[string]any{"revision": 6}).Code != 200 || request("POST", "/admin/articles/"+id+"/publish", admin.AccessToken, map[string]any{"revision": 7}).Code != 200 || pub().Code != 200 {
		t.Fatal("restore last public version failed")
	}
	created := request("POST", "/admin/articles", admin.AccessToken, first)
	var other Article
	if created.Code != 201 || json.Unmarshal(created.Body.Bytes(), &other) != nil {
		t.Fatal("second article creation")
	}
	if request("POST", "/admin/articles/"+other.ID+"/publish", admin.AccessToken, map[string]any{"revision": 1}).Code != 409 {
		t.Fatal("duplicate slug accepted")
	}

	secondArticle := first
	secondArticle.Slug = "second-post"
	if request("PUT", "/admin/articles/"+other.ID+"/draft", admin.AccessToken, map[string]any{"revision": 1, "draft": secondArticle}).Code != 200 {
		t.Fatal("second draft update failed")
	}
	if request("POST", "/admin/articles/"+other.ID+"/publish", admin.AccessToken, map[string]any{"revision": 2}).Code != 200 {
		t.Fatal("second publish failed")
	}
	if _, e = pool.Exec(ctx, `UPDATE articles SET first_published_at=now()-interval '1 day' WHERE id=$1`, id); e != nil {
		t.Fatal(e)
	}
	page := func(offset string) string {
		r := request("GET", "/articles?limit=1&offset="+offset, "", nil)
		var data struct {
			Articles []PublicArticle `json:"articles"`
		}
		if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &data) != nil || len(data.Articles) != 1 {
			t.Fatal("pagination failed")
		}
		return data.Articles[0].Slug
	}
	if page("0") != "second-post" || page("1") != "first-post" {
		t.Fatal("publication order or pagination incorrect")
	}
	var wg sync.WaitGroup
	codes := make(chan int, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); codes <- save(8, second) }()
	}
	wg.Wait()
	close(codes)
	ok, conflict := 0, 0
	for c := range codes {
		if c == 200 {
			ok++
		} else if c == 409 {
			conflict++
		}
	}
	if ok != 1 || conflict != 1 {
		t.Fatal("concurrent saves did not conflict")
	}

	// A request authorized before an uncommitted disable must recheck inside the write transaction.
	blocker, e := pool.Begin(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer blocker.Rollback(ctx)
	if _, e = blocker.Exec(ctx, `UPDATE users SET status='disabled' WHERE email='admin@example.test'`); e != nil {
		t.Fatal(e)
	}
	writeDone := make(chan int, 1)
	go func() {
		writeDone <- request("POST", "/admin/articles", admin.AccessToken, Draft{Title: "must-not-exist"}).Code
	}()
	deadline := time.Now().Add(5 * time.Second)
	waiting := false
	for time.Now().Before(deadline) {
		var n int
		if e = pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE datname=current_database() AND pid<>pg_backend_pid() AND wait_event_type='Lock' AND query LIKE '%SELECT role,status,email_verified_at IS NOT NULL FROM users%FOR SHARE%'`).Scan(&n); e != nil {
			t.Fatal("lock inspection failed")
		}
		if n > 0 {
			waiting = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !waiting {
		t.Fatal("article write did not wait for authorization lock")
	}
	if e = blocker.Commit(ctx); e != nil {
		t.Fatal(e)
	}
	if <-writeDone != 401 {
		t.Fatal("stale authorization permitted write")
	}
	var leaked int
	if e = pool.QueryRow(ctx, `SELECT count(*) FROM article_versions WHERE title='must-not-exist'`).Scan(&leaked); e != nil || leaked != 0 {
		t.Fatal("write survived account disable")
	}
	if _, e = pool.Exec(ctx, `UPDATE users SET status='active' WHERE email='admin@example.test'`); e != nil {
		t.Fatal(e)
	}

	// Exercise role demotion and session revocation after middleware has read old state.
	forceInFlight := func(update string, args []any, queryPattern string, want int) {
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		if _, err = tx.Exec(ctx, update, args...); err != nil {
			t.Fatal(err)
		}
		done := make(chan int, 1)
		go func() {
			done <- request("POST", "/admin/articles", admin.AccessToken, Draft{Title: "must-not-exist"}).Code
		}()
		deadline := time.Now().Add(5 * time.Second)
		blocked := false
		for time.Now().Before(deadline) {
			var n int
			err = pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE datname=current_database() AND pid<>pg_backend_pid() AND wait_event_type='Lock' AND query LIKE $1`, queryPattern).Scan(&n)
			if err != nil {
				t.Fatal("lock inspection failed")
			}
			if n > 0 {
				blocked = true
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if !blocked {
			t.Fatal("write did not wait for authorization lock")
		}
		if err = tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if <-done != want {
			t.Fatal("write ignored authorization change")
		}
	}
	forceInFlight(`UPDATE users SET role='member' WHERE email='admin@example.test'`, nil, "%SELECT role,status,email_verified_at IS NOT NULL FROM users%FOR SHARE%", 403)
	if _, e = pool.Exec(ctx, `UPDATE users SET role='admin' WHERE email='admin@example.test'`); e != nil {
		t.Fatal(e)
	}
	_, sessionID, e := keys.Verify(admin.AccessToken)
	if e != nil {
		t.Fatal(e)
	}
	forceInFlight(`UPDATE sessions SET revoked_at=now() WHERE id=$1`, []any{sessionID}, "%SELECT revoked_at IS NULL AND expires_at%FOR SHARE%", 401)
	admin, e = authentication.Login(ctx, "admin@example.test", "integration-password-123")
	if e != nil {
		t.Fatal("admin relogin after revocation failed")
	}
	if e = authentication.Logout(ctx, admin.RefreshToken, false); e != nil {
		t.Fatal("logout failed")
	}
	if request("GET", "/admin/articles", admin.AccessToken, nil).Code != 401 {
		t.Fatal("revoked administrator session accepted")
	}
	admin, e = authentication.Login(ctx, "admin@example.test", "integration-password-123")
	if e != nil {
		t.Fatal("admin relogin failed")
	}
	_, e = pool.Exec(ctx, `UPDATE users SET status='disabled' WHERE email='admin@example.test'`)
	if e != nil {
		t.Fatal(e)
	}
	if request("GET", "/admin/articles", admin.AccessToken, nil).Code != 401 {
		t.Fatal("disabled administrator accepted")
	}
}
