package main

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
)

func testApp(t *testing.T) *app {
	t.Helper()
	db, err := openDatabase(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return &app{db: db, auth: authConfig{origin: "https://gifts.test", secure: true}}
}

func request(t *testing.T, h http.Handler, method, path, body string, cookie *http.Cookie, status int) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Origin", "https://gifts.test")
	if cookie != nil {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != status {
		t.Fatalf("%s %s: got %d, want %d: %s", method, path, w.Code, status, w.Body.String())
	}
	return w
}

func sessionFrom(t *testing.T, w *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, c := range w.Result().Cookies() {
		if c.Name == sessionCookie && c.Value != "" {
			return c
		}
	}
	t.Fatal("session cookie missing")
	return nil
}

func TestListSharingAndPrices(t *testing.T) {
	a := testApp(t)
	hash, err := passwordHash("test password 123")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(`INSERT INTO users(username,password) VALUES ('alice',?),('bob',?)`, hash, hash); err != nil {
		t.Fatal(err)
	}
	h := a.handler(t.TempDir())
	login := func(name string) *http.Cookie {
		return sessionFrom(t, request(t, h, "POST", "/api/auth/login", `{"username":"`+name+`","password":"test password 123"}`, nil, 204))
	}
	alice, bob := login("alice"), login("bob")
	request(t, h, "POST", "/api/groups", `{"name":"Kids"}`, alice, 201)
	request(t, h, "POST", "/api/lists", `{"groupId":1,"year":2025}`, alice, 201)
	request(t, h, "POST", "/api/lists", `{"groupId":1,"year":2026}`, alice, 201)
	const gifts = "/api/lists/2/gifts"
	const shares = "/api/lists/2/shares"
	const blank = `{"recipient":"Pat","name":"Book","priceCents":null,"status":"Idea"}`
	const zero = `{"recipient":"Pat","name":"Craft","priceCents":0,"status":"Wrapped"}`
	request(t, h, "GET", gifts, "", nil, 401)
	request(t, h, "GET", gifts, "", bob, 404)
	request(t, h, "POST", gifts, blank, alice, 204)
	request(t, h, "PUT", shares, `{"username":"BOB","role":"viewer"}`, alice, 204)
	request(t, h, "GET", gifts, "", bob, 200)
	request(t, h, "GET", "/api/lists/1/gifts", "", bob, 404)
	request(t, h, "POST", gifts, zero, bob, 403)
	request(t, h, "GET", shares, "", bob, 403)
	request(t, h, "PUT", shares, `{"username":"bob","role":"editor"}`, alice, 204)
	request(t, h, "POST", gifts, zero, bob, 204)
	request(t, h, "PUT", gifts+"/2", zero, bob, 204)
	w := request(t, h, "GET", gifts, "", alice, 200)
	var values []gift
	if err := json.Unmarshal(w.Body.Bytes(), &values); err != nil {
		t.Fatal(err)
	}
	if len(values) != 2 || values[0].PriceCents != nil || values[1].PriceCents == nil || *values[1].PriceCents != 0 || values[0].RecipientID != values[1].RecipientID {
		t.Fatalf("expected blank and zero prices for the same recipient: %s", w.Body.String())
	}
	r := httptest.NewRequest("POST", gifts, strings.NewReader(zero))
	r.AddCookie(bob)
	r.Header.Set("Origin", "https://other.test")
	csrf := httptest.NewRecorder()
	h.ServeHTTP(csrf, r)
	if csrf.Code != 403 {
		t.Fatalf("cross-origin write status: %d", csrf.Code)
	}
	request(t, h, "DELETE", shares+"/bob", "", alice, 204)
	request(t, h, "GET", gifts, "", bob, 404)
	request(t, h, "DELETE", gifts+"/2", "", alice, 204)
	request(t, h, "POST", "/api/auth/logout", "", alice, 204)
	request(t, h, "GET", gifts, "", alice, 401)
}

func TestOIDCSignInAndLink(t *testing.T) {
	a := testApp(t)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	encode := base64.RawURLEncoding.EncodeToString
	var mu sync.Mutex
	var nonce, challenge string
	const subject = "alice-authentik"
	exp := time.Now().Add(time.Minute).Unix()
	provider := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		issuer := "https://" + r.Host
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			reply(w, 200, map[string]any{"issuer": issuer, "authorization_endpoint": issuer + "/authorize",
				"token_endpoint": issuer + "/token", "jwks_uri": issuer + "/keys", "id_token_signing_alg_values_supported": []string{"RS256"}})
		case "/keys":
			reply(w, 200, map[string]any{"keys": []any{map[string]string{"kty": "RSA", "kid": "test", "alg": "RS256",
				"n": encode(key.N.Bytes()), "e": encode(big.NewInt(int64(key.E)).Bytes())}}})
		case "/token":
			mu.Lock()
			defer mu.Unlock()
			_ = r.ParseForm()
			verifier := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
			if r.Form.Get("code") != "fake-code" || encode(verifier[:]) != challenge {
				problem(w, 400, "Invalid test exchange")
				return
			}
			claims, _ := json.Marshal(map[string]any{"iss": issuer, "sub": subject, "aud": "test-client", "exp": exp,
				"iat": time.Now().Unix(), "nonce": nonce, "preferred_username": "alice"})
			payload := encode([]byte(`{"alg":"RS256","kid":"test"}`)) + "." + encode(claims)
			digest := sha256.Sum256([]byte(payload))
			signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
			if err != nil {
				problem(w, 500, "Signing failed")
				return
			}
			reply(w, 200, map[string]any{"access_token": "test", "token_type": "Bearer", "id_token": payload + "." + encode(signature)})
		default:
			http.NotFound(w, r)
		}
	}))
	defer provider.Close()
	issuer := provider.URL
	t.Setenv("PUBLIC_ORIGIN", "https://gifts.test")
	t.Setenv("AUTH_MODE", "")
	if err := a.configureAuth(context.Background()); err != nil {
		t.Fatal(err)
	}
	handler := a.handler(t.TempDir())
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.ServeHTTP(w, r.WithContext(oidc.ClientContext(r.Context(), provider.Client())))
	})
	request(t, h, "GET", "/api/admin/login", "", nil, 401)
	request(t, h, "POST", "/api/auth/setup", `{"username":"alice","password":"123456789"}`, nil, 400)
	setupInfo := request(t, h, "GET", "/api/auth/session", "", nil, 200)
	if !strings.Contains(setupInfo.Body.String(), `"setup":true`) {
		t.Fatal(setupInfo.Body.String())
	}
	local := sessionFrom(t, request(t, h, "POST", "/api/auth/setup", `{"username":"alice","password":"1234567890"}`, nil, 204))
	request(t, h, "POST", "/api/auth/setup", `{"username":"extra","password":"test password 123"}`, nil, 409)
	request(t, h, "POST", "/api/admin/users", `{"username":"bob","password":"test password 123"}`, local, 204)
	bob := sessionFrom(t, request(t, h, "POST", "/api/auth/login", `{"username":"bob","password":"test password 123"}`, nil, 204))
	request(t, h, "GET", "/api/admin/login", "", bob, 403)
	request(t, h, "PUT", "/api/admin/login", "{}", bob, 403)
	request(t, h, "POST", "/api/admin/login/test", `{"issuer":"`+issuer+`"}`, local, 204)
	request(t, h, "PUT", "/api/admin/login", `{"revision":0,"password":true,"enabled":true,"autoRegister":true,"name":"Family SSO",
  "issuer":"`+issuer+`","clientId":"test-client","clientSecret":"test-secret"}`, local, 204)
	configured := request(t, h, "GET", "/api/admin/login", "", local, 200)
	if strings.Contains(configured.Body.String(), "test-secret") || !strings.Contains(configured.Body.String(), `"hasSecret":true`) {
		t.Fatal("client secret must not be returned")
	}
	request(t, h, "PUT", "/api/admin/login", `{"revision":0}`, local, 409)
	link := request(t, h, "POST", "/api/auth/oidc/link", `{"password":"1234567890"}`, local, 200)
	var destination struct{ URL string }
	if err := json.Unmarshal(link.Body.Bytes(), &destination); err != nil {
		t.Fatal(err)
	}

	callback := func(w *httptest.ResponseRecorder, location string, session *http.Cookie) string {
		t.Helper()
		u, err := url.Parse(location)
		if err != nil {
			t.Fatal(err)
		}
		q := u.Query()
		newNonce, newChallenge := q.Get("nonce"), q.Get("code_challenge")
		mu.Lock()
		nonce, challenge = newNonce, newChallenge
		mu.Unlock()
		if newNonce == "" || newChallenge == "" || q.Get("redirect_uri") != "https://gifts.test/api/auth/oidc/callback" {
			t.Fatal("incorrect authorization URL")
		}
		r := httptest.NewRequest("GET", "/api/auth/oidc/callback?state="+url.QueryEscape(q.Get("state"))+"&code=fake-code", nil)
		for _, c := range w.Result().Cookies() {
			r.AddCookie(c)
		}
		if session != nil {
			r.AddCookie(session)
		}
		out := httptest.NewRecorder()
		h.ServeHTTP(out, r)
		if out.Code != 303 {
			t.Fatalf("callback returned %d: %s", out.Code, out.Body.String())
		}
		if out.Header().Get("Location") == "/" {
			oidcSession := sessionFrom(t, out)
			details := request(t, h, "GET", "/api/auth/session", "", oidcSession, 200)
			if !strings.Contains(details.Body.String(), `"username":"alice"`) {
				t.Fatal("OIDC signed in to the wrong account")
			}
		}
		return out.Header().Get("Location")
	}
	if got := callback(link, destination.URL, nil); got != "/?link=failed" {
		t.Fatalf("unbound link: %s", got)
	}
	if got := callback(link, destination.URL, local); got != "/?link=ok" {
		t.Fatalf("link: %s", got)
	}
	start := request(t, h, "GET", "/api/auth/oidc", "", nil, 302)
	if got := callback(start, start.Header().Get("Location"), nil); got != "/" {
		t.Fatalf("OIDC sign-in: %s", got)
	}
	request(t, h, "PUT", "/api/admin/login", `{"revision":1,"password":false,"enabled":true,"autoRegister":false,"name":"Family SSO",
  "issuer":"`+issuer+`","clientId":"test-client"}`, local, 204)
	request(t, h, "POST", "/api/auth/login", `{"username":"alice","password":"test password 123"}`, nil, 404)
	saved, err := a.settings(context.Background())
	if err != nil || saved.Password || saved.AutoRegister || saved.Secret != "test-secret" {
		t.Fatalf("incorrect persisted settings: %v", err)
	}
	start = request(t, h, "GET", "/api/auth/oidc", "", nil, 302)
	if got := callback(start, start.Header().Get("Location"), nil); got != "/" {
		t.Fatalf("linked user cannot sign in with auto-registration disabled: %s", got)
	}
	if _, err := a.oidcAccount(context.Background(), saved, issuer, "new-subject", "another"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("auto-registration should be disabled: %v", err)
	}

}

func TestExistingInstallKeepsFirstAccountAsAdmin(t *testing.T) {
	a := testApp(t)
	if _, err := a.db.Exec(`INSERT INTO users(username) VALUES ('owner'),('member')`); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AUTH_MODE", "both")
	t.Setenv("OIDC_ISSUER", "https://sso.example.test")
	t.Setenv("OIDC_CLIENT_ID", "legacy-client")
	t.Setenv("OIDC_CLIENT_SECRET", "legacy-secret")
	if err := a.configureAuth(context.Background()); err != nil {
		t.Fatal(err)
	}
	var owner string
	if err := a.db.QueryRow(`SELECT username FROM instance_admin JOIN users ON users.id=instance_admin.user_id`).Scan(&owner); err != nil || owner != "owner" {
		t.Fatalf("unexpected upgraded administrator %q: %v", owner, err)
	}
	t.Setenv("OIDC_CLIENT_SECRET", "different-secret")
	if err := a.configureAuth(context.Background()); err != nil {
		t.Fatal(err)
	}
	settings, err := a.settings(context.Background())
	if err != nil || settings.Secret != "legacy-secret" || !settings.Enabled || !settings.Password {
		t.Fatalf("existing settings were not preserved: %v", err)
	}
}

func TestDatabaseCreatesMissingDirectoryAndReopens(t *testing.T) {
	t.Setenv("DATA_DIR", filepath.Join(t.TempDir(), "nested #?", "store"))
	t.Setenv("DATABASE_PATH", "")
	path := databasePath()
	db, err := openDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO users(username) VALUES ('owner')`); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	db, err = openDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var username, mode string
	var foreignKeys int
	if err := db.QueryRow(`SELECT username FROM users`).Scan(&username); err != nil || username != "owner" {
		t.Fatalf("reopen database: %q %v", username, err)
	}
	if err := db.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil || mode != "wal" {
		t.Fatalf("journal mode: %q %v", mode, err)
	}
	if err := db.QueryRow(`PRAGMA foreign_keys`).Scan(&foreignKeys); err != nil || foreignKeys != 1 {
		t.Fatalf("foreign keys: %d %v", foreignKeys, err)
	}
	t.Setenv("DATABASE_PATH", filepath.Join(t.TempDir(), "override.db"))
	if databasePath() != os.Getenv("DATABASE_PATH") {
		t.Fatal("explicit database path must take precedence")
	}
}

func TestGiftOrderIsScopedAndPersists(t *testing.T) {
	a := testApp(t)
	hash, err := passwordHash("gift-order-test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(`INSERT INTO users(username,password) VALUES ('alice',?),('bob',?);
		INSERT INTO groups(id,owner,name) VALUES (1,1,'Kids');
		INSERT INTO lists(id,group_id,owner,year) VALUES (1,1,1,2025),(2,1,1,2026);
		INSERT INTO recipients(id,owner,name) VALUES (1,1,'Alex'),(2,1,'Jamie');
		INSERT INTO gifts(id,list_id,owner,recipient_id,name,status) VALUES
		(1,1,1,1,'Book','Idea'),(2,1,1,1,'Ball','Idea'),(3,1,1,1,'Puzzle','Idea'),
		(4,1,1,2,'Train','Idea'),(5,2,1,1,'Game','Idea'),(6,1,1,2,'Toy','Idea');
		INSERT INTO shares VALUES (1,2,'viewer')`, hash, hash); err != nil {
		t.Fatal(err)
	}
	h := a.handler(t.TempDir())
	login := func(username string) *http.Cookie {
		return sessionFrom(t, request(t, h, "POST", "/api/auth/login", `{"username":"`+username+`","password":"gift-order-test"}`, nil, 204))
	}
	alice, bob := login("alice"), login("bob")
	const list = "/api/lists/1/gifts"
	assertOrder := func(expected ...int64) {
		t.Helper()
		var gifts []gift
		w := request(t, a.handler(t.TempDir()), "GET", list, "", alice, 200)
		if err := json.Unmarshal(w.Body.Bytes(), &gifts); err != nil {
			t.Fatal(err)
		}
		var got []int64
		for _, row := range gifts {
			got = append(got, row.ID)
		}
		if !slices.Equal(got, expected) {
			t.Fatalf("gift order %v, want %v", got, expected)
		}
	}
	assertOrder(1, 2, 3, 4, 6)
	request(t, h, "PUT", list+"/3/order", `{"targetId":1}`, bob, 403)
	request(t, h, "PUT", list+"/3/order", `{"targetId":4}`, alice, 409)
	request(t, h, "PUT", list+"/3/order", `{"targetId":5}`, alice, 409)
	request(t, h, "PUT", list+"/3/order", `{"targetId":1}`, alice, 204)
	request(t, h, "PUT", "/api/lists/1/shares", `{"username":"bob","role":"editor"}`, alice, 204)
	request(t, h, "PUT", list+"/1/order", `{"targetId":2,"after":true}`, bob, 204)
	assertOrder(3, 2, 1, 4, 6)
	request(t, h, "PUT", list+"/6/order", `{"targetId":4}`, alice, 204)
	request(t, h, "PUT", list+"/3", `{"recipient":"Jamie","name":"Puzzle","status":"Idea"}`, alice, 204)
	assertOrder(2, 1, 6, 4, 3)
}

func TestSalesTaxPreferencesArePersonal(t *testing.T) {
	a := testApp(t)
	hash, err := passwordHash("tax-test-password")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(`INSERT INTO users(username,password) VALUES ('alice',?),('bob',?)`, hash, hash); err != nil {
		t.Fatal(err)
	}
	h := a.handler(t.TempDir())
	login := func(username string) *http.Cookie {
		return sessionFrom(t, request(t, h, "POST", "/api/auth/login", `{"username":"`+username+`","password":"tax-test-password"}`, nil, 204))
	}
	alice, bob := login("alice"), login("bob")
	const route = "/api/account/tax"
	request(t, h, "GET", route, "", nil, 401)
	request(t, h, "PUT", route, `{"ratePpm":1000001}`, alice, 400)
	request(t, h, "PUT", route, `{"ratePpm":0}`, alice, 204)
	owner := request(t, h, "GET", route, "", alice, 200)
	if !strings.Contains(owner.Body.String(), `"ratePpm":0`) {
		t.Fatal(owner.Body.String())
	}
	member := request(t, h, "GET", route, "", bob, 200)
	if !strings.Contains(member.Body.String(), `"ratePpm":null`) {
		t.Fatal(member.Body.String())
	}
}

func TestGiftPlacementSplitsDuplicatesAndMoves(t *testing.T) {
	a := testApp(t)
	hash, err := passwordHash("gift-placement-test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(`INSERT INTO users VALUES (1,'alice',?),(2,'bob',?);
		INSERT INTO groups(id,owner,name) VALUES(1,1,'Kids'),(2,1,'Family'),(3,2,'Other');
		INSERT INTO lists(id,owner,group_id,year) VALUES(1,1,1,2026);
		INSERT INTO shares VALUES (1,2,'editor');`, hash, hash); err != nil {
		t.Fatal(err)
	}
	h := a.handler(t.TempDir())
	login := func(name string) *http.Cookie {
		return sessionFrom(t, request(t, h, "POST", "/api/auth/login", `{"username":"`+name+`","password":"gift-placement-test"}`, nil, 204))
	}
	alice, bob := login("alice"), login("bob")
	const path = "/api/lists/1/gifts"
	const split = `{"name":"Puzzle","priceCents":1999,"status":"Wish List","recipients":[{"recipient":"Alex","groupId":1},{"recipient":"Bobbie","groupId":2}],"distribution":"split"}`
	request(t, h, "POST", path, split, bob, 403)
	read := func(route string) []gift {
		t.Helper()
		var list []gift
		w := request(t, h, "GET", route, "", alice, 200)
		if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
			t.Fatal(err)
		}
		return list
	}
	if len(read(path)) != 0 {
		t.Fatal("a rejected placement left a partial gift")
	}
	request(t, h, "POST", path, split, alice, 204)
	const family = "/api/lists/2/gifts"
	first, second := read(path), read(family)
	if len(first) != 1 || len(second) != 1 || *first[0].PriceCents != 1000 || *second[0].PriceCents != 999 ||
		first[0].Status != "Wish List" || second[0].Status != "Wish List" || first[0].SplitCount != 2 || second[0].SplitCount != 2 {
		t.Fatalf("wrong split: %v %v", first, second)
	}
	request(t, h, "PUT", path+"/1", `{"name":"Puzzle","priceCents":1000,"status":"Wish List","recipients":[{"recipient":"Bobbie","groupId":2}]}`, alice, 204)
	if len(read(path)) != 0 || len(read(family)) != 2 {
		t.Fatal("gift did not move across groups")
	}
	request(t, h, "POST", path, `{"name":"Book","priceCents":500,"status":"Idea","category":"Stocking","recipients":[{"recipient":"Alex"},{"recipient":"Jamie"}],"distribution":"duplicate"}`, alice, 204)
	rows := read(path)
	if len(rows) != 2 || *rows[0].PriceCents != 500 || *rows[1].PriceCents != 500 || rows[0].SplitCount != 0 || rows[1].Category != "Stocking" {
		t.Fatalf("wrong duplicate: %v", rows)
	}
	request(t, h, "POST", path, `{"name":"Invalid","status":"Idea","recipients":[{"recipient":"Alex","groupId":3}]}`, alice, 403)
}

func TestDeletingAdminUserEndsAccessAndBlocksSSORegistration(t *testing.T) {
	a := testApp(t)
	hash, err := passwordHash("user-delete-test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(`INSERT INTO users VALUES(1,'owner',?),(2,'example-member',?),(3,'gift-owner',?);
		INSERT INTO identities VALUES('https://id.example.test','subject-2',2);
		INSERT INTO groups(owner,name) VALUES(3,'Family');`, hash, hash, hash); err != nil {
		t.Fatal(err)
	}
	h := a.handler(t.TempDir())
	login := func(username string) *http.Cookie {
		return sessionFrom(t, request(t, h, "POST", "/api/auth/login", `{"username":"`+username+`","password":"user-delete-test"}`, nil, 204))
	}
	owner, member := login("owner"), login("example-member")
	const route = "/api/admin/users/"
	request(t, h, "DELETE", route+"2", `{"username":"example-member"}`, member, 403)
	request(t, h, "DELETE", route+"1", `{"username":"owner"}`, owner, 403)
	request(t, h, "DELETE", route+"3", `{"username":"gift-owner"}`, owner, 409)
	request(t, h, "DELETE", route+"2", `{"username":"outdated-name"}`, owner, 409)
	users := request(t, h, "GET", "/api/admin/users", "", owner, 200)
	if !strings.Contains(users.Body.String(), `"username":"example-member","admin":false,"hasPassword":true,"hasOidc":true`) {
		t.Fatal(users.Body.String())
	}
	request(t, h, "DELETE", route+"2", `{"username":"example-member"}`, owner, 204)
	request(t, h, "GET", "/api/lists", "", member, 401)
	request(t, h, "POST", "/api/auth/login", `{"username":"example-member","password":"user-delete-test"}`, nil, 401)
	s := loginSettings{AutoRegister: true}
	for _, identity := range []struct{ subject, name string }{
		{"subject-2", "renamed-at-provider"},
		{"another-subject", "EXAMPLE-MEMBER"},
	} {
		_, err := a.oidcAccount(context.Background(), s, "https://id.example.test", identity.subject, identity.name)
		if !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("deleted account could register again: %v", err)
		}
	}
}

func TestGiftNumbersFollowPurchaseStatusAndRecipientOrder(t *testing.T) {
	a := testApp(t)
	hash, err := passwordHash("numbering-test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(`INSERT INTO users(username,password) VALUES ('alice',?);
		INSERT INTO groups(id,owner,name) VALUES (1,1,'Kids');
		INSERT INTO lists(id,group_id,owner,year) VALUES (1,1,1,2026);
		INSERT INTO recipients(id,owner,name) VALUES (1,1,'Alex'),(2,1,'Jamie');
		INSERT INTO gifts(id,list_id,owner,recipient_id,name,status,gift_number) VALUES
		(1,1,1,1,'Book','Idea',''),(2,1,1,1,'Puzzle','Wrapped',''),
		(3,1,1,1,'Bike','Unspecified','A7'),(4,1,1,1,'Ball','Purchased',''),
		(5,1,1,2,'Train','Purchased','')`, hash); err != nil {
		t.Fatal(err)
	}
	h := a.handler(t.TempDir())
	alice := sessionFrom(t, request(t, h, "POST", "/api/auth/login", `{"username":"alice","password":"numbering-test"}`, nil, 204))
	const list = "/api/lists/1/gifts"
	check := func(want ...string) {
		t.Helper()
		var rows []gift
		if err := json.Unmarshal(request(t, h, "GET", list, "", alice, 200).Body.Bytes(), &rows); err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, row := range rows {
			got = append(got, row.Name+"#"+row.GiftNumber)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
	check("Book#", "Puzzle#1", "Bike#A7", "Ball#2", "Train#1")
	request(t, h, "PUT", list+"/1", `{"recipient":"Alex","name":"Book","status":"Purchased"}`, alice, 204)
	check("Book#1", "Puzzle#2", "Bike#A7", "Ball#3", "Train#1")
	request(t, h, "PUT", list+"/1", `{"recipient":"Alex","name":"Book","status":"Received"}`, alice, 204)
	check("Book#1", "Puzzle#2", "Bike#A7", "Ball#3", "Train#1")
	request(t, h, "PUT", list+"/4/order", `{"targetId":1}`, alice, 204)
	check("Ball#1", "Book#2", "Puzzle#3", "Bike#A7", "Train#1")
	request(t, h, "PUT", list+"/1", `{"recipient":"Alex","name":"Book","status":"Wish List"}`, alice, 204)
	check("Ball#1", "Book#", "Puzzle#2", "Bike#A7", "Train#1")
	request(t, h, "DELETE", list+"/4", "", alice, 204)
	check("Book#", "Puzzle#1", "Bike#A7", "Train#1")
}

func TestBulkGiftStatusIsAtomicAndPreservesDetails(t *testing.T) {
	a := testApp(t)
	hash, err := passwordHash("bulk-update-test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(`INSERT INTO users(username,password) VALUES ('alice',?),('bob',?);
		INSERT INTO groups(id,owner,name) VALUES (1,1,'Kids');
		INSERT INTO lists(id,group_id,owner,year) VALUES (1,1,1,2026),(2,1,1,2025);
		INSERT INTO shares VALUES (1,2,'viewer');
		INSERT INTO recipients(id,owner,name) VALUES (1,1,'Alex'),(2,1,'Jamie');
		INSERT INTO gifts(id,list_id,owner,recipient_id,name,status,price_cents) VALUES
		(1,1,1,1,'Book','Idea',100),(2,1,1,2,'Book','Idea',101),(3,2,1,1,'Game','Idea',200);
		INSERT INTO gift_flags(gift_id,wish_list,split_count) VALUES (1,1,2),(2,1,2)`, hash, hash); err != nil {
		t.Fatal(err)
	}
	h := a.handler(t.TempDir())
	login := func(name string) *http.Cookie {
		return sessionFrom(t, request(t, h, "POST", "/api/auth/login", `{"username":"`+name+`","password":"bulk-update-test"}`, nil, 204))
	}
	alice, bob := login("alice"), login("bob")
	const list = "/api/lists/1/gifts"
	const route = list + "/status"
	const purchase = `{"ids":[1,2],"status":"Purchased"}`
	check := func(status, number string) {
		t.Helper()
		var rows []gift
		if err := json.Unmarshal(request(t, h, "GET", list, "", alice, 200).Body.Bytes(), &rows); err != nil {
			t.Fatal(err)
		}
		if len(rows) != 2 {
			t.Fatalf("got %d gifts", len(rows))
		}
		for i, g := range rows {
			if g.Status != status || g.GiftNumber != number || g.SplitCount != 2 || g.PriceCents == nil || *g.PriceCents != int64(100+i) {
				t.Fatalf("unexpected gift %+v", g)
			}
		}
	}
	request(t, h, "PUT", route, purchase, bob, 403)
	request(t, h, "PUT", route, `{"ids":[1],"status":"Invalid"}`, alice, 400)
	request(t, h, "PUT", route, `{"ids":[],"status":"Idea"}`, alice, 400)
	request(t, h, "PUT", route, `{"ids":[1,3],"status":"Purchased"}`, alice, 409)
	check("Wish List", "")
	request(t, h, "PUT", "/api/lists/1/shares", `{"username":"bob","role":"editor"}`, alice, 204)
	request(t, h, "PUT", route, purchase, bob, 204)
	check("Purchased", "1")
	request(t, h, "PUT", route, `{"ids":[1,2],"status":"Received"}`, alice, 204)
	check("Received", "1")
	request(t, h, "PUT", route, `{"ids":[1,2],"status":"Wrapped"}`, alice, 204)
	check("Wrapped", "1")
	request(t, h, "PUT", route, `{"ids":[1,2],"status":"Wish List"}`, alice, 204)
	check("Wish List", "")
}

func TestRecipientOrderAndDoubleDigitGiftNumbers(t *testing.T) {
	a := testApp(t)
	hash, err := passwordHash("recipient-order-test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(`INSERT INTO users(username,password) VALUES ('alice',?),('bob',?);
		INSERT INTO groups(id,owner,name) VALUES (1,1,'Kids');
		INSERT INTO lists(id,group_id,owner,year) VALUES (1,1,1,2026),(2,1,1,2025);
		INSERT INTO shares VALUES (1,2,'viewer');
		INSERT INTO recipients(id,owner,name) VALUES (1,1,'Alex'),(2,1,'Jamie'),(3,1,'Sam');
		WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<12)
		INSERT INTO gifts(id,list_id,owner,recipient_id,name,status)
		SELECT i,1,1,1,'Gift '||i,CASE WHEN i=5 THEN 'Idea' WHEN i%2=0 THEN 'Wrapped' ELSE 'Purchased' END FROM n;
		INSERT INTO gifts(id,list_id,owner,recipient_id,name,status) VALUES
		(13,1,1,2,'Book','Purchased'),(14,2,1,1,'Ball','Purchased'),
		(15,2,1,2,'Train','Purchased'),(16,2,1,3,'Bike','Idea')`, hash, hash); err != nil {
		t.Fatal(err)
	}
	h := a.handler(t.TempDir())
	login := func(name string) *http.Cookie {
		return sessionFrom(t, request(t, h, "POST", "/api/auth/login", `{"username":"`+name+`","password":"recipient-order-test"}`, nil, 204))
	}
	alice, bob := login("alice"), login("bob")
	read := func(list string) []gift {
		t.Helper()
		var rows []gift
		if err := json.Unmarshal(request(t, h, "GET", "/api/lists/"+list+"/gifts", "", alice, 200).Body.Bytes(), &rows); err != nil {
			t.Fatal(err)
		}
		return rows
	}
	const path = "/api/lists/1/recipient-order"
	const reverse = `{"ids":[2,1]}`
	request(t, h, "PUT", path, reverse, bob, 403)
	request(t, h, "PUT", "/api/lists/1/gifts/12/order", `{"targetId":11}`, alice, 204)
	before := read("1")
	if len(before) != 13 || before[9].GiftNumber != "9" || before[10].ID != 12 || before[10].GiftNumber != "10" || before[11].ID != 11 || before[11].GiftNumber != "11" {
		t.Fatalf("incorrect sequence after moving gifts: %+v", before)
	}
	request(t, h, "PUT", "/api/lists/1/shares", `{"username":"bob","role":"editor"}`, alice, 204)
	request(t, h, "PUT", path, reverse, bob, 204)
	for _, invalid := range []string{`{"ids":[1,1]}`, `{"ids":[1,3]}`, `{"ids":[1]}`} {
		request(t, h, "PUT", path, invalid, alice, 409)
	}
	after := read("1")
	if len(after) != 13 || after[0].ID != 13 || after[0].GiftNumber != "1" || !slices.Equal(after[1:], before[:12]) {
		t.Fatalf("moving recipients changed gift order or numbers: %+v", after)
	}
	if other := read("2"); len(other) != 3 || other[0].RecipientID != 1 || other[1].RecipientID != 2 {
		t.Fatalf("another year's order changed: %+v", other)
	}
}

func TestMixedImportedAndPurchasedNumbers(t *testing.T) {
	var items []gift
	for _, label := range []string{"1", "2", "3", "7", "5", "9", "", "6", "", "", "", ""} {
		status := "Unspecified"
		if label == "" {
			status = "Purchased"
		}
		items = append(items, gift{RecipientID: 1, giftInput: giftInput{Status: status, GiftNumber: label}})
	}
	items = append(items, gift{RecipientID: 2, giftInput: giftInput{Status: "Wrapped"}})
	numberGifts(items)
	for i, want := range []string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "10", "11", "12", "1"} {
		if !items[i].Numbered || items[i].GiftNumber != want {
			t.Fatalf("row %d got %+v, want number %s", i, items[i], want)
		}
	}
	if items[3].Status != "Unspecified" || items[3].ManualGiftNumber != "7" {
		t.Fatalf("lost stored label: %+v", items[3])
	}
}

func TestCombineAndSeparateGifts(t *testing.T) {
	a := testApp(t)
	hash, err := passwordHash("combine-test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(`INSERT INTO users(username,password) VALUES ('alice',?),('bob',?);
		INSERT INTO groups(id,owner,name) VALUES (1,1,'Kids');
		INSERT INTO lists(id,group_id,owner,year) VALUES (1,1,1,2026),(2,1,1,2025);
		INSERT INTO recipients(id,owner,name) VALUES (1,1,'Alex'),(2,1,'Jamie');
		INSERT INTO shares VALUES (1,2,'viewer');
		INSERT INTO gifts(id,list_id,owner,recipient_id,name,status,price_cents) VALUES
		(1,1,1,1,'Pencils','Idea',550),(2,1,1,1,'Puzzle','Wrapped',1200),
		(3,1,1,1,'Notebook','Purchased',700),(4,1,1,2,'Train','Purchased',999),
		(5,2,1,1,'Game','Idea',123);
		INSERT INTO gift_flags(gift_id,split_count) VALUES (3,2)`, hash, hash); err != nil {
		t.Fatal(err)
	}
	h := a.handler(t.TempDir())
	login := func(name string) *http.Cookie {
		return sessionFrom(t, request(t, h, "POST", "/api/auth/login", `{"username":"`+name+`","password":"combine-test"}`, nil, 204))
	}
	alice, bob := login("alice"), login("bob")
	const list = "/api/lists/1/gifts"
	read := func() []gift {
		t.Helper()
		var rows []gift
		if err := json.Unmarshal(request(t, h, "GET", list, "", alice, 200).Body.Bytes(), &rows); err != nil {
			t.Fatal(err)
		}
		return rows
	}
	const historyPath = "/api/lists/1/history"
	history := func() []giftEvent {
		t.Helper()
		var events []giftEvent
		if err := json.Unmarshal(request(t, h, "GET", historyPath, "", bob, 200).Body.Bytes(), &events); err != nil {
			t.Fatal(err)
		}
		return events
	}
	request(t, h, "GET", historyPath, "", nil, 401)
	request(t, h, "GET", "/api/lists/2/history", "", bob, 404)
	request(t, h, "PUT", list+"/3/order", `{"targetId":1,"combine":true,"expectedIds":[1,2,3]}`, alice, 409)
	if len(history()) != 0 || read()[0].BundleID != 0 {
		t.Fatal("stale merge changed the list or history")
	}
	const join = `{"targetId":1,"combine":true}`
	request(t, h, "PUT", list+"/3/order", join, bob, 403)
	request(t, h, "PUT", list+"/4/order", join, alice, 409)
	request(t, h, "PUT", list+"/3/order", `{"targetId":5,"combine":true}`, alice, 409)
	request(t, h, "PUT", list+"/3/order", `{"targetId":1,"combine":true,"expectedIds":[1,3]}`, alice, 204)
	events := history()
	if len(events) != 1 || events[0].Actor != "alice" || events[0].Action != "Merged" || events[0].Recipient != "Alex" || events[0].Items != "Pencils + Notebook" || events[0].Created <= 0 {
		t.Fatalf("unexpected merge history: %+v", events)
	}
	if got := request(t, h, "GET", "/api/lists/2/history", "", alice, 200).Body.String(); strings.TrimSpace(got) != "[]" {
		t.Fatalf("history leaked to another year: %s", got)
	}
	rows := read()
	if len(rows) != 4 || rows[0].BundleID == 0 || rows[0].BundleID != rows[1].BundleID ||
		rows[0].GiftNumber != "1" || rows[1].GiftNumber != "1" || rows[2].GiftNumber != "2" || rows[3].GiftNumber != "1" ||
		rows[0].Status != "Idea" || rows[1].Status != "Purchased" || rows[1].SplitCount != 2 ||
		*rows[0].PriceCents != 550 || *rows[1].PriceCents != 700 {
		t.Fatalf("combined rows: %+v", rows)
	}
	request(t, h, "PUT", list+"/3/order", join, alice, 409)
	request(t, h, "PUT", list+"/3/order", `{"targetId":2,"after":true}`, alice, 204)
	request(t, h, "PUT", list+"/status", `{"ids":[1],"status":"Wrapped"}`, alice, 204)
	rows = read()
	if rows[0].ID != 2 || rows[1].ID != 1 || rows[2].ID != 3 || rows[2].Status != "Purchased" ||
		rows[1].GiftNumber != "2" || rows[2].GiftNumber != "2" {
		t.Fatalf("moved rows: %+v", rows)
	}
	request(t, h, "DELETE", list+"/1/bundle", "", bob, 403)
	request(t, h, "DELETE", list+"/1/bundle", "", alice, 204)
	rows = read()
	if len(rows) != 4 || rows[1].BundleID != 0 || rows[2].BundleID != 0 || rows[2].GiftNumber != "3" {
		t.Fatalf("separated rows: %+v", rows)
	}
	request(t, h, "PUT", list+"/3/order", join, alice, 204)
	request(t, h, "PUT", list+"/1", `{"recipient":"Jamie","name":"Pencils","status":"Wrapped"}`, alice, 204)
	for _, g := range read() {
		if g.BundleID != 0 {
			t.Fatalf("moved to different recipient: %+v", g)
		}
	}
	request(t, h, "PUT", list+"/3/order", `{"targetId":2,"combine":true}`, alice, 204)
	request(t, h, "DELETE", list+"/2", "", alice, 204)
	rows = read()
	if len(rows) != 3 || rows[0].ID != 3 || rows[0].BundleID != 0 || rows[0].GiftNumber != "1" {
		t.Fatalf("deleted one item: %+v", rows)
	}
	events = history()
	if len(events) != 8 || events[0].Action != "Deleted" || events[0].Items != "Puzzle" || events[4].Action != "Separated" || events[4].Items != "Pencils + Notebook" || events[5].Action != "Marked Wrapped" || events[6].Action != "Reordered" {
		t.Fatalf("unexpected gift history: %+v", events)
	}
}

func TestStockingItemsDoNotAdvanceGiftNumbers(t *testing.T) {
	items := []gift{
		{RecipientID: 1, giftInput: giftInput{Status: "Purchased"}},
		{RecipientID: 1, giftInput: giftInput{Status: "Purchased", Category: "Stocking"}},
		{RecipientID: 1, giftInput: giftInput{Status: "Unspecified", Category: " stocking ", GiftNumber: "8"}},
		{RecipientID: 1, BundleID: 1, giftInput: giftInput{Status: "Wrapped", Category: "STOCKING"}},
		{RecipientID: 1, BundleID: 1, giftInput: giftInput{Status: "Purchased", Category: "Stocking"}},
		{RecipientID: 1, BundleID: 2, giftInput: giftInput{Status: "Wrapped", Category: "Stocking"}},
		{RecipientID: 1, BundleID: 2, giftInput: giftInput{Status: "Purchased"}},
		{RecipientID: 1, giftInput: giftInput{Status: "Wrapped"}},
	}
	numberGifts(items)
	for i, want := range []string{"1", "", "8", "", "", "2", "2", "3"} {
		if items[i].GiftNumber != want || items[i].Numbered != (i == 0 || i >= 5) {
			t.Fatalf("row %d: got %+v, want %q", i, items[i], want)
		}
	}
}

func TestSharedGiftEdits(t *testing.T) {
	a := testApp(t)
	hash, err := passwordHash("shared-edit-test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(`INSERT INTO users(username,password) VALUES ('alice',?),('bob',?);
		INSERT INTO groups(id,owner,name) VALUES (1,1,'Kids');
		INSERT INTO lists(id,group_id,owner,year) VALUES (1,1,1,2026),(2,1,1,2025);
		INSERT INTO shares VALUES (1,2,'viewer');
		INSERT INTO recipients(id,owner,name) VALUES (1,1,'Alex'),(2,1,'Jamie');
		INSERT INTO gifts(id,list_id,owner,recipient_id,name,price_cents,status,giver,category,notes) VALUES
		(1,1,1,1,'Book',400,'Purchased','GG','Reading','First'),
		(2,1,1,1,'Pen',NULL,'Idea','Home','Wish List','Second'),
		(3,1,1,2,'Ball',600,'Wrapped','GG','','Third'),
		(4,2,1,1,'Game',700,'Idea','','','');
		INSERT INTO gift_bundles VALUES (1,7),(2,7);
		INSERT INTO gift_flags(gift_id,split_count) VALUES (1,2)`, hash, hash); err != nil {
		t.Fatal(err)
	}
	h := a.handler(t.TempDir())
	login := func(name string) *http.Cookie {
		return sessionFrom(t, request(t, h, "POST", "/api/auth/login", `{"username":"`+name+`","password":"shared-edit-test"}`, nil, 204))
	}
	alice, bob := login("alice"), login("bob")
	const path = "/api/lists/1/gifts"
	read := func() []gift {
		t.Helper()
		var rows []gift
		if err := json.Unmarshal(request(t, h, "GET", path, "", alice, 200).Body.Bytes(), &rows); err != nil {
			t.Fatal(err)
		}
		if len(rows) != 3 {
			t.Fatalf("got %d rows", len(rows))
		}
		return rows
	}
	const giver = `{"ids":[1,2,3],"giver":"Santa"}`
	request(t, h, "PATCH", path, giver, bob, 403)
	request(t, h, "PATCH", path, `{"ids":[1,2]}`, alice, 400)
	request(t, h, "PATCH", path, `{"ids":[1,2],"status":"Bad","giver":"GG"}`, alice, 400)
	request(t, h, "PATCH", path, `{"ids":[1],"bundleId":7,"giver":"Home"}`, alice, 409)
	request(t, h, "PATCH", path, `{"ids":[1,4],"giver":"MD","notes":"Oops"}`, alice, 409)
	if rows := read(); rows[0].Giver != "GG" || rows[0].Notes != "First" || rows[1].Giver != "Home" {
		t.Fatalf("unexpected partial update: %+v", rows)
	}
	request(t, h, "PATCH", path, giver, alice, 204)
	rows := read()
	for i, status := range []string{"Purchased", "Wish List", "Wrapped"} {
		if rows[i].Giver != "Santa" || rows[i].Status != status {
			t.Fatalf("giver-only update: %+v", rows)
		}
	}
	request(t, h, "PATCH", path, `{"ids":[2,1],"bundleId":7,"category":"Stocking"}`, alice, 204)
	rows = read()
	if rows[0].Numbered || rows[1].Status != "Wish List" || rows[1].Notes != "Second" {
		t.Fatalf("category-only update: %+v", rows)
	}
	request(t, h, "PATCH", path, `{"ids":[1,2],"bundleId":7,"status":"Wrapped","giver":"","notes":"Together","category":""}`, alice, 204)
	rows = read()
	for _, item := range rows[:2] {
		if item.Status != "Wrapped" || item.Giver != "" || item.Category != "" || item.Notes != "Together" || item.BundleID != 7 || item.GiftNumber != "1" {
			t.Fatalf("unexpected combined edit: %+v", item)
		}
	}
	if rows[0].SplitCount != 2 || rows[0].PriceCents == nil || *rows[0].PriceCents != 400 || rows[1].PriceCents != nil || rows[2].Notes != "Third" || rows[2].Giver != "Santa" {
		t.Fatalf("unrelated details changed: %+v", rows)
	}
}

func TestReceivedStatusUpgrade(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	oldSchema := strings.Replace(schema, "'Received', ", "", 1)
	if _, err := db.Exec(oldSchema + `
        INSERT INTO users(id,username) VALUES (1,'Alex');
        INSERT INTO groups VALUES (1,1,'Family');
        INSERT INTO lists VALUES (1,1,1,2026);
        INSERT INTO recipients VALUES (1,1,'Sam');
        INSERT INTO gifts(id,list_id,owner,recipient_id,name,status) VALUES
            (1,1,1,1,'Book','Purchased'),(2,1,1,1,'Pen','Wrapped');
        INSERT INTO gift_order VALUES (1,2);
        INSERT INTO gift_flags VALUES (1,0,3);
        INSERT INTO gift_bundles VALUES (1,5),(2,5);`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	upgraded, err := openDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	defer upgraded.Close()
	if _, err := upgraded.Exec("UPDATE gifts SET status='Received' WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	var ok bool
	if err := upgraded.QueryRow(`SELECT status='Received' AND position=2 AND split_count=3 AND bundle_id=5
        AND (SELECT count(*) FROM gift_bundles)=2 AND (SELECT foreign_keys FROM pragma_foreign_keys)=1
        FROM gifts JOIN gift_order ON gifts.id=gift_order.gift_id JOIN gift_flags USING(gift_id)
        JOIN gift_bundles USING(gift_id) WHERE gifts.id=1`).Scan(&ok); err != nil || !ok {
		t.Fatalf("upgrade failed to preserve gift details: %v", err)
	}
}
