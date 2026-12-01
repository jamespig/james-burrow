package database

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

func TestIntegrationArticleConstraints(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal("database setup")
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	b := make([]byte, 8)
	if _, err = rand.Read(b); err != nil {
		t.Fatal(err)
	}
	schema := "jam21_" + hex.EncodeToString(b)
	if _, err = db.Exec(`CREATE SCHEMA ` + schema); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, e := db.Exec(`DROP SCHEMA ` + schema + ` CASCADE`); e != nil {
			t.Error("schema cleanup")
		}
	}()
	if _, err = db.Exec(`SET search_path TO ` + schema); err != nil {
		t.Fatal(err)
	}
	if err = goose.SetDialect("postgres"); err != nil {
		t.Fatal(err)
	}
	if err = goose.Up(db, filepath.Join("..", "..", "migrations")); err != nil {
		t.Fatal(err)
	}
	if err = goose.Up(db, filepath.Join("..", "..", "migrations")); err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO users(id,email,display_name) VALUES ('00000000-0000-4000-8000-000000000001','author@example.test','Author');
 INSERT INTO articles(id,author_id) VALUES ('10000000-0000-4000-8000-000000000001','00000000-0000-4000-8000-000000000001'),('10000000-0000-4000-8000-000000000002','00000000-0000-4000-8000-000000000001');
 INSERT INTO article_versions(id,article_id) VALUES ('20000000-0000-4000-8000-000000000001','10000000-0000-4000-8000-000000000001'),('20000000-0000-4000-8000-000000000002','10000000-0000-4000-8000-000000000002');
 UPDATE articles SET draft_version_id='20000000-0000-4000-8000-000000000001' WHERE id='10000000-0000-4000-8000-000000000001'`)
	if err != nil {
		t.Fatal("incomplete draft setup failed", err)
	}
	if _, err = db.Exec(`UPDATE articles SET draft_version_id='20000000-0000-4000-8000-000000000002' WHERE id='10000000-0000-4000-8000-000000000001'`); err == nil {
		t.Fatal("cross-article version accepted")
	}
	if _, err = db.Exec(`UPDATE articles SET slug='first-post',first_published_at=now(),last_published_at=now(),published_version_id=draft_version_id,draft_version_id=NULL,is_published=true WHERE id='10000000-0000-4000-8000-000000000001'`); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`UPDATE articles SET slug='changed' WHERE id='10000000-0000-4000-8000-000000000001'`); err == nil {
		t.Fatal("published slug changed")
	}
	if _, err = db.Exec(`UPDATE articles SET is_published=false WHERE id='10000000-0000-4000-8000-000000000001'`); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`UPDATE articles SET slug='first-post',first_published_at=now() WHERE id='10000000-0000-4000-8000-000000000002'`); err == nil {
		t.Fatal("unpublished slug released")
	}
	if _, err = db.Exec(`UPDATE articles SET slug='Invalid Slug',first_published_at=now() WHERE id='10000000-0000-4000-8000-000000000002'`); err == nil {
		t.Fatal("invalid slug accepted")
	}
	if _, err = db.Exec(`UPDATE articles SET is_published=true WHERE id='10000000-0000-4000-8000-000000000002'`); err == nil {
		t.Fatal("publication without version accepted")
	}
	if _, err = db.Exec(`INSERT INTO article_version_tags(version_id,tag) VALUES ('20000000-0000-4000-8000-000000000001','tag-one'),('20000000-0000-4000-8000-000000000002','tag-two')`); err != nil {
		t.Fatal(err)
	}
	var n int
	if err = db.QueryRow(`SELECT count(*) FROM article_version_tags WHERE version_id='20000000-0000-4000-8000-000000000001' AND tag='tag-two'`).Scan(&n); err != nil || n != 0 {
		t.Fatal("tags not isolated")
	}
}
