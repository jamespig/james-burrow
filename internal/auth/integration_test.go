package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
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
	"github.com/jamespig/james-burrow/internal/management"
	"github.com/jamespig/james-burrow/internal/registration"
	"github.com/pressly/goose/v3"
	"golang.org/x/crypto/argon2"
)

type captureMail struct{ token string }

func (c *captureMail) SendVerification(_ context.Context, _ string, token string) error {
	c.token = token
	return nil
}

func TestIntegrationLoginSession(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL")
	}
	ctx := context.Background()
	db, e := sql.Open("pgx", dsn)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	b := make([]byte, 8)
	if _, e = rand.Read(b); e != nil {
		t.Fatal(e)
	}
	schema := "jam11_" + hex.EncodeToString(b)
	if _, e = db.Exec("CREATE SCHEMA " + schema); e != nil {
		t.Fatal(e)
	}
	defer db.Exec("DROP SCHEMA " + schema + " CASCADE")
	if _, e = db.Exec("SET search_path TO " + schema); e != nil {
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
		t.Fatal(e)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	cfg.ConnConfig.RuntimeParams["timezone"] = "America/New_York"
	pool, e := pgxpool.NewWithConfig(ctx, cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer pool.Close()
	// Seven days means exactly 168 hours even across a daylight-saving transition.
	var elapsed float64
	if e = pool.QueryRow(ctx, `SELECT EXTRACT(EPOCH FROM ((TIMESTAMPTZ '2026-03-07 12:00:00 America/New_York' + interval '168 hours') - TIMESTAMPTZ '2026-03-07 12:00:00 America/New_York'))`).Scan(&elapsed); e != nil || elapsed != 604800 {
		t.Fatal("session duration varies across DST")
	}

	salt := []byte("0123456789abcdef")
	hash := argon2.IDKey([]byte("long-password-123"), salt, 2, 19456, 1, 32)
	encoded := "$argon2id$v=19$m=19456,t=2,p=1$" + base64.RawStdEncoding.EncodeToString(salt) + "$" + base64.RawStdEncoding.EncodeToString(hash)
	_, e = pool.Exec(ctx, `INSERT INTO users(id,email,display_name,email_verified_at) VALUES ('00000000-0000-4000-8000-000000000001','person@example.com','Person',now())`)
	if e != nil {
		t.Fatal(e)
	}
	_, e = pool.Exec(ctx, `INSERT INTO password_credentials(user_id,password_hash) VALUES ('00000000-0000-4000-8000-000000000001',$1)`, encoded)
	if e != nil {
		t.Fatal(e)
	}
	// Exercise JAM-10 registration with its real password encoder.
	_, e = pool.Exec(ctx, `INSERT INTO registration_allowlist(email) VALUES ('registered@example.com')`)
	if e != nil {
		t.Fatal(e)
	}
	mail := &captureMail{}
	reg := registration.New(pool, mail)
	if e = reg.Register(ctx, "registered@example.com"); e != nil {
		t.Fatal(e)
	}
	if e = reg.Complete(ctx, mail.token, "long-password-123", "Registered"); e != nil {
		t.Fatal(e)
	}
	_, e = pool.Exec(ctx, `DELETE FROM registration_allowlist WHERE email='registered@example.com'`)
	if e != nil {
		t.Fatal(e)
	}
	key := base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("a", 32)))
	keys, _ := NewKeys("one", key, "", "")
	svc := Service{pool, keys}
	if _, e = svc.Login(ctx, "registered@example.com", "long-password-123"); e != nil {
		t.Fatal("registered member could not log in")
	}
	for _, test := range []struct{ email, password, update string }{
		{"unknown@example.com", "long-password-123", ""}, {"person@example.com", "wrong", ""},
		{"person@example.com", "long-password-123", `UPDATE users SET status='disabled' WHERE email='person@example.com'`},
		{"person@example.com", "long-password-123", `UPDATE users SET status='active',email_verified_at=NULL WHERE email='person@example.com'`},
	} {
		if test.update != "" {
			if _, e = pool.Exec(ctx, test.update); e != nil {
				t.Fatal(e)
			}
		}
		var before, after int
		if e = pool.QueryRow(ctx, `SELECT count(*) FROM sessions`).Scan(&before); e != nil {
			t.Fatal(e)
		}
		if _, e = svc.Login(ctx, test.email, test.password); e != ErrCredentials {
			t.Fatal("invalid credentials accepted")
		}
		if e = pool.QueryRow(ctx, `SELECT count(*) FROM sessions`).Scan(&after); e != nil || before != after {
			t.Fatal("failed login created session")
		}
	}
	if _, e = pool.Exec(ctx, `UPDATE users SET status='active',email_verified_at=now() WHERE email='person@example.com'`); e != nil {
		t.Fatal(e)
	}
	// Force refresh insertion failure to check transaction rollback.
	if _, e = pool.Exec(ctx, `ALTER TABLE refresh_tokens ADD CONSTRAINT reject_test CHECK (false) NOT VALID`); e != nil {
		t.Fatal(e)
	}
	var before, after int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM sessions`).Scan(&before)
	if _, e = svc.Login(ctx, "person@example.com", "long-password-123"); e == nil {
		t.Fatal("expected transaction failure")
	}
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM sessions`).Scan(&after)
	if before != after {
		t.Fatal("partial session persisted")
	}
	if _, e = pool.Exec(ctx, `ALTER TABLE refresh_tokens DROP CONSTRAINT reject_test`); e != nil {
		t.Fatal(e)
	}
	if _, e = svc.Login(ctx, "person@example.com", "wrong"); e != ErrCredentials {
		t.Fatal("wrong password accepted")
	}
	result, e := svc.Login(ctx, " PERSON@example.com ", "long-password-123")
	if e != nil {
		t.Fatal(e)
	}
	if time.Until(result.SessionExpiresAt) < (7*24*time.Hour - time.Minute) {
		t.Fatal("incorrect session expiry")
	}
	// Verify only the refresh hash is stored, along with exact session lifetime.
	digest := sha256.Sum256([]byte(result.RefreshToken))
	var count int
	if e = pool.QueryRow(ctx, `SELECT count(*) FROM refresh_tokens r JOIN sessions s ON s.id=r.session_id WHERE r.token_hash=$1 AND EXTRACT(EPOCH FROM s.expires_at-s.created_at)=604800`, hex.EncodeToString(digest[:])).Scan(&count); e != nil || count != 1 {
		t.Fatal("refresh hash or expiry incorrect")
	}
	handler := Handler{Service: &svc}
	protected := handler.Protect(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }), true)
	request := func(token string) int {
		r := httptest.NewRequest("GET", "/test", nil)
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		protected.ServeHTTP(w, r)
		return w.Code
	}
	memberRoute := handler.Protect(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }), false)
	memberRequest := httptest.NewRequest("GET", "/test-member", nil)
	memberRequest.Header.Set("Authorization", "Bearer "+result.AccessToken)
	memberResponse := httptest.NewRecorder()
	memberRoute.ServeHTTP(memberResponse, memberRequest)
	if memberResponse.Code != 204 {
		t.Fatal("member route rejected")
	}
	invalidID, e := keys.Sign("invalid-uuid", "also-invalid", time.Now())
	if e != nil {
		t.Fatal(e)
	}
	if request(invalidID) != 401 {
		t.Fatal("malformed identifiers accepted")
	}
	if request("") != 401 || request(result.AccessToken) != 403 {
		t.Fatal("member authorization failed")
	}
	loginRequest := func(body string) *http.Request {
		r := httptest.NewRequest("POST", "/auth/login", strings.NewReader(body))
		r.Header.Set("Origin", adminOrigin)
		r.Header.Set("Content-Type", "application/json")
		return r
	}

	deniedLogin := httptest.NewRecorder()
	forged := loginRequest(`{"email":"person@example.com","password":"long-password-123"}`)
	forged.Header.Set("Origin", "https://other.jamespig.com")
	handler.Login(deniedLogin, forged)
	if deniedLogin.Code != 403 {
		t.Fatal("cross-origin login accepted")
	}
	login := httptest.NewRecorder()
	handler.Login(login, loginRequest(`{"email":"person@example.com","password":"bad"}`))
	var errorBody map[string]any
	if login.Code != 401 || json.Unmarshal(login.Body.Bytes(), &errorBody) != nil || login.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("login failure response invalid")
	}

	success := httptest.NewRecorder()
	handler.Login(success, loginRequest(`{"email":"person@example.com","password":"long-password-123"}`))
	var response Result
	if success.Code != 200 || success.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(success.Body.Bytes(), &response) != nil || response.AccessToken == "" || response.RefreshToken != "" || response.TokenType != "Bearer" || response.ExpiresIn != 900 || response.SessionExpiresAt.IsZero() {
		t.Fatal("invalid success response")
	}

	cookies := success.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != refreshCookieName || !cookies[0].Secure || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode || cookies[0].Domain != "" || cookies[0].Path != "/" {
		t.Fatal("refresh cookie invalid")
	}
	var csrfBody struct {
		CSRF string `json:"csrf_token"`
	}
	if json.Unmarshal(success.Body.Bytes(), &csrfBody) != nil || csrfBody.CSRF == "" {
		t.Fatal("CSRF missing")
	}
	wrong := httptest.NewRequest("POST", "/auth/refresh", nil)
	wrong.AddCookie(cookies[0])
	wrong.Header.Set("Origin", "https://other.jamespig.com")
	wrong.Header.Set("X-CSRF-Token", csrfBody.CSRF)
	rr := httptest.NewRecorder()
	handler.Refresh(rr, wrong)
	if rr.Code != 403 {
		t.Fatal("wrong origin accepted")
	}
	wrong = httptest.NewRequest("POST", "/auth/refresh", nil)
	wrong.AddCookie(cookies[0])
	wrong.Header.Set("Origin", adminOrigin)
	wrong.Header.Set("X-CSRF-Token", "bad")
	rr = httptest.NewRecorder()
	handler.Refresh(rr, wrong)
	if rr.Code != 403 {
		t.Fatal("invalid CSRF accepted")
	}
	valid := httptest.NewRequest("POST", "/auth/refresh", nil)
	valid.AddCookie(cookies[0])
	valid.Header.Set("Origin", adminOrigin)
	valid.Header.Set("X-CSRF-Token", csrfBody.CSRF)
	rr = httptest.NewRecorder()
	handler.Refresh(rr, valid)
	if rr.Code != 200 || len(rr.Result().Cookies()) != 1 {
		t.Fatal("browser refresh failed")
	}

	latestCookie := rr.Result().Cookies()[0]
	var rotatedCSRF struct {
		CSRF string `json:"csrf_token"`
	}
	if json.Unmarshal(rr.Body.Bytes(), &rotatedCSRF) != nil || rotatedCSRF.CSRF == "" {
		t.Fatal("rotated csrf missing")
	}
	reload := httptest.NewRequest("GET", "/auth/csrf", nil)
	reload.AddCookie(latestCookie)
	csrfResponse := httptest.NewRecorder()
	handler.CSRF(csrfResponse, reload)
	var reloaded struct {
		CSRF string `json:"csrf_token"`
	}
	if csrfResponse.Code != 200 || json.Unmarshal(csrfResponse.Body.Bytes(), &reloaded) != nil || reloaded.CSRF != rotatedCSRF.CSRF {
		t.Fatal("CSRF reload failed")
	}
	logoutReq := httptest.NewRequest("POST", "/auth/logout", nil)
	logoutReq.AddCookie(latestCookie)
	logoutReq.Header.Set("Origin", adminOrigin)
	logoutReq.Header.Set("X-CSRF-Token", reloaded.CSRF)
	logoutResponse := httptest.NewRecorder()
	handler.Logout(logoutResponse, logoutReq)
	if logoutResponse.Code != 204 || len(logoutResponse.Result().Cookies()) != 1 || logoutResponse.Result().Cookies()[0].MaxAge >= 0 {
		t.Fatal("cookie logout failed")
	}
	for _, body := range []string{`{"email":"unknown@example.com","password":"long-password-123"}`, `{"email":"person@example.com","password":"wrong"}`} {
		recorder := httptest.NewRecorder()
		handler.Login(recorder, loginRequest(body))
		var data struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if recorder.Code != 401 || json.Unmarshal(recorder.Body.Bytes(), &data) != nil || data.Error.Code != "INVALID_CREDENTIALS" || data.Error.Message != "Invalid credentials." {
			t.Fatal("credential failure response differs")
		}
	}
	role, e := svc.Authenticate(ctx, result.AccessToken)
	if e != nil || role != "member" {
		t.Fatal("authentication failed")
	}
	_, e = pool.Exec(ctx, `UPDATE users SET role='admin'`)
	if e != nil {
		t.Fatal(e)
	}
	role, e = svc.Authenticate(ctx, result.AccessToken)
	if e != nil || role != "admin" || request(result.AccessToken) != 204 {
		t.Fatal("role change not observed")
	}
	if _, e = pool.Exec(ctx, `UPDATE users SET role='member' WHERE email='person@example.com'`); e != nil {
		t.Fatal(e)
	}
	if request(result.AccessToken) != 403 {
		t.Fatal("role demotion not observed")
	}
	if _, e = pool.Exec(ctx, `UPDATE users SET status='disabled' WHERE email='person@example.com'`); e != nil {
		t.Fatal(e)
	}
	if request(result.AccessToken) != 401 {
		t.Fatal("disabled user accepted")
	}
	if _, e = pool.Exec(ctx, `UPDATE users SET status='active' WHERE email='person@example.com'`); e != nil {
		t.Fatal(e)
	}
	if _, e = pool.Exec(ctx, `UPDATE sessions SET created_at=now()-interval '8 days',expires_at=now()-interval '1 day' WHERE user_id=(SELECT id FROM users WHERE email='person@example.com')`); e != nil {
		t.Fatal(e)
	}
	if request(result.AccessToken) != 401 {
		t.Fatal("expired session accepted")
	}
	if _, e = pool.Exec(ctx, `UPDATE sessions SET expires_at=now()+interval '1 day' WHERE user_id=(SELECT id FROM users WHERE email='person@example.com')`); e != nil {
		t.Fatal(e)
	}
	_, e = pool.Exec(ctx, `UPDATE sessions SET revoked_at=now()`)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = svc.Authenticate(ctx, result.AccessToken); e != ErrUnauthorized {
		t.Fatal("revoked session accepted")
	}

	// Rotations keep the original fixed expiry; replay revokes the entire session.
	issued, e := svc.Login(ctx, "registered@example.com", "long-password-123")
	if e != nil {
		t.Fatal("refresh test login failed")
	}
	refreshed, e := svc.Refresh(ctx, issued.RefreshToken)
	if e != nil || !refreshed.SessionExpiresAt.Equal(issued.SessionExpiresAt) {
		t.Fatal("rotation failed or extended session")
	}
	if _, e = svc.Refresh(ctx, issued.RefreshToken); e != ErrUnauthorized {
		t.Fatal("refresh replay accepted")
	}
	if _, e = svc.Authenticate(ctx, refreshed.AccessToken); e != ErrUnauthorized {
		t.Fatal("replay did not revoke session")
	}
	concurrent, e := svc.Login(ctx, "registered@example.com", "long-password-123")
	if e != nil {
		t.Fatal("concurrent login failed")
	}
	var wg sync.WaitGroup
	outcomes := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _, err := svc.Refresh(ctx, concurrent.RefreshToken); outcomes <- err }()
	}
	wg.Wait()
	close(outcomes)
	successes, denied := 0, 0
	for err := range outcomes {
		if err == nil {
			successes++
		} else if err == ErrUnauthorized {
			denied++
		} else {
			t.Fatal("unexpected refresh failure")
		}
	}
	if successes != 1 || denied != 1 {
		t.Fatal("concurrent refresh did not rotate once")
	}
	if _, e = svc.Authenticate(ctx, concurrent.AccessToken); e != ErrUnauthorized {
		t.Fatal("reused token did not revoke session")
	}
	logout, e := svc.Login(ctx, "registered@example.com", "long-password-123")
	if e != nil {
		t.Fatal("logout test login failed")
	}
	if e = svc.Logout(ctx, logout.RefreshToken, false); e != nil {
		t.Fatal("logout failed")
	}
	if _, e = svc.Authenticate(ctx, logout.AccessToken); e != ErrUnauthorized {
		t.Fatal("logout did not revoke")
	}

	allA, e := svc.Login(ctx, "registered@example.com", "long-password-123")
	if e != nil {
		t.Fatal("all session login failed")
	}
	allB, e := svc.Login(ctx, "registered@example.com", "long-password-123")
	if e != nil {
		t.Fatal("all session login failed")
	}
	allCurrent, e := svc.Refresh(ctx, allA.RefreshToken)
	if e != nil {
		t.Fatal("all session rotation failed")
	}
	if e = svc.Logout(ctx, allA.RefreshToken, true); e != ErrUnauthorized {
		t.Fatal("used refresh permitted logout all")
	}
	if _, e = svc.Authenticate(ctx, allB.AccessToken); e != nil {
		t.Fatal("used refresh revoked another session")
	}
	if e = svc.Logout(ctx, allCurrent.RefreshToken, true); e != nil {
		t.Fatal("logout all failed")
	}
	for _, token := range []string{allCurrent.AccessToken, allB.AccessToken} {
		if _, e = svc.Authenticate(ctx, token); e != ErrUnauthorized {
			t.Fatal("logout all left session active")
		}
	}
	if _, e = svc.Refresh(ctx, allB.RefreshToken); e != ErrUnauthorized {
		t.Fatal("logout all left refresh usable")
	}
	expired, e := svc.Login(ctx, "registered@example.com", "long-password-123")
	if e != nil {
		t.Fatal("expiry test login failed")
	}
	expiredHash, _ := refreshHash(expired.RefreshToken)
	if _, e = pool.Exec(ctx, `UPDATE sessions SET created_at=now()-interval '8 days',expires_at=now()-interval '1 day' WHERE id=(SELECT session_id FROM refresh_tokens WHERE token_hash=$1)`, expiredHash); e != nil {
		t.Fatal(e)
	}
	if e = svc.Logout(ctx, expired.RefreshToken, true); e != ErrUnauthorized {
		t.Fatal("expired refresh permitted logout all")
	}

	// Cleanup preserves even used hashes of live sessions, skips locked rows, and removes expired hashes.
	lock, e := pool.Begin(ctx)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = lock.Exec(ctx, `SELECT id FROM refresh_tokens WHERE token_hash=$1 FOR UPDATE`, expiredHash); e != nil {
		t.Fatal(e)
	}
	if _, e = CleanupExpiredRefreshBatch(ctx, pool, 500); e != nil {
		t.Fatal("cleanup failed")
	}
	var retained int
	if e = pool.QueryRow(ctx, `SELECT count(*) FROM refresh_tokens WHERE token_hash=$1`, expiredHash).Scan(&retained); e != nil || retained != 1 {
		t.Fatal("cleanup removed locked record")
	}
	if e = lock.Rollback(ctx); e != nil {
		t.Fatal(e)
	}
	if _, e = CleanupExpiredRefreshBatch(ctx, pool, 500); e != nil {
		t.Fatal("cleanup retry failed")
	}
	if e = pool.QueryRow(ctx, `SELECT count(*) FROM refresh_tokens WHERE token_hash=$1`, expiredHash).Scan(&retained); e != nil || retained != 0 {
		t.Fatal("expired refresh retained")
	}
	activeForCleanup, e := svc.Login(ctx, "registered@example.com", "long-password-123")
	if e != nil {
		t.Fatal("cleanup active login failed")
	}
	if _, e = svc.Refresh(ctx, activeForCleanup.RefreshToken); e != nil {
		t.Fatal("cleanup active rotation failed")
	}
	activeHash, _ := refreshHash(activeForCleanup.RefreshToken)
	if _, e = CleanupExpiredRefreshBatch(ctx, pool, 500); e != nil {
		t.Fatal("cleanup live session failed")
	}
	if e = pool.QueryRow(ctx, `SELECT count(*) FROM refresh_tokens WHERE token_hash=$1`, activeHash).Scan(&retained); e != nil || retained != 1 {
		t.Fatal("live session replay evidence removed")
	}
	recovery, e := svc.Login(ctx, "registered@example.com", "long-password-123")
	if e != nil {
		t.Fatal("recovery test login failed")
	}
	wg.Add(2)
	var rotateErr, recoverErr error
	var rotated Result
	go func() { defer wg.Done(); rotated, rotateErr = svc.Refresh(ctx, recovery.RefreshToken) }()
	go func() {
		defer wg.Done()
		recoverErr = management.New(pool).RecoverAdmin(ctx, "registered@example.com", "replacement-password-123")
	}()
	wg.Wait()
	if recoverErr != nil {
		t.Fatal("password recovery failed")
	}
	if rotateErr != nil && rotateErr != ErrUnauthorized {
		t.Fatal("unexpected refresh failure during recovery")
	}
	if rotateErr == nil {
		if _, e = svc.Authenticate(ctx, rotated.AccessToken); e != ErrUnauthorized {
			t.Fatal("refresh session survived recovery")
		}
	}
	if _, e = svc.Refresh(ctx, recovery.RefreshToken); e != ErrUnauthorized {
		t.Fatal("old refresh survived recovery")
	}

	// Queue recovery before refresh after refresh has looked up the old token.
	controlled, e := svc.Login(ctx, "registered@example.com", "replacement-password-123")
	if e != nil {
		t.Fatal("controlled test login failed")
	}
	blocker, e := pool.Begin(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer blocker.Rollback(ctx)
	if _, e = blocker.Exec(ctx, `SELECT id FROM users WHERE email=$1 FOR UPDATE`, "registered@example.com"); e != nil {
		t.Fatal(e)
	}
	waitForLock := func(pattern string) {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			var n int
			err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE datname=current_database() AND pid<>pg_backend_pid() AND wait_event_type='Lock' AND query LIKE $1`, pattern).Scan(&n)
			if err != nil {
				t.Fatal("lock inspection failed")
			}
			if n > 0 {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("expected transaction did not wait")
	}
	recoveryDone := make(chan error, 1)
	go func() {
		recoveryDone <- management.New(pool).RecoverAdmin(ctx, "registered@example.com", "another-replacement-123")
	}()
	waitForLock("%SELECT u.id::text,p.password_hash FROM users u JOIN password_credentials%FOR UPDATE OF u,p%")
	refreshDone := make(chan error, 1)
	go func() { _, err := svc.Refresh(ctx, controlled.RefreshToken); refreshDone <- err }()
	waitForLock("%SELECT status='active' AND email_verified_at IS NOT NULL FROM users WHERE id=%FOR UPDATE%")
	if e = blocker.Rollback(ctx); e != nil {
		t.Fatal(e)
	}
	if e = <-recoveryDone; e != nil {
		t.Fatal("queued recovery failed")
	}
	if e = <-refreshDone; e != ErrUnauthorized {
		t.Fatal("stale refresh survived recovery")
	}
	pool.Close()
	if request(result.AccessToken) != 503 {
		t.Fatal("database failure must fail closed")
	}
}
