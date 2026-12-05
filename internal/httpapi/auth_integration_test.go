//go:build integration

package httpapi

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"theblinksframe-backend/internal/auth"
	"theblinksframe-backend/internal/httpapi/gen"
	"theblinksframe-backend/internal/models"
)

// TestAuthEndToEnd drives the real router, auth service and database the way the
// frontend does: log in, call /auth/me, refresh, log out.
func TestAuthEndToEnd(t *testing.T) {
	api := newAPI(t)
	svc := auth.NewService(testDB, []byte("integration-secret-at-least-32-bytes!"), nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if _, err := svc.BootstrapOwner(t.Context(), "Kwame", "+233241234567", "a long owner passphrase"); err != nil {
		t.Fatal(err)
	}
	router := api.router

	jar := map[string]string{} // the browser's cookies
	send := func(method, path, body, csrf string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if csrf != "" {
			req.Header.Set(csrfHeader, csrf)
		}
		for name, value := range jar {
			// Like a browser, send each cookie only under its path.
			if name == refreshCookieName && path != refreshCookiePath {
				continue
			}
			req.AddCookie(&http.Cookie{Name: name, Value: value})
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		for _, c := range rec.Result().Cookies() {
			if c.MaxAge < 0 {
				delete(jar, c.Name)
			} else {
				jar[c.Name] = c.Value
			}
		}
		return rec
	}
	sessionOf := func(rec *httptest.ResponseRecorder) gen.AuthSession {
		t.Helper()
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d; body %s", rec.Code, rec.Body)
		}
		var s gen.AuthSession
		if err := json.Unmarshal(rec.Body.Bytes(), &s); err != nil {
			t.Fatal(err)
		}
		return s
	}

	login := sessionOf(send("POST", "/api/v1/auth/login", `{"login":"024 123 4567","password":"a long owner passphrase"}`, ""))
	if login.Staff.Role != gen.OWNER || jar[accessCookieName] == "" || jar[refreshCookieName] == "" {
		t.Fatalf("login = %+v, cookies %v", login, jar)
	}
	me := sessionOf(send("GET", "/api/v1/auth/me", "", ""))
	if me.CsrfToken != login.CsrfToken || me.Staff.Id != login.Staff.Id {
		t.Errorf("/auth/me = %+v, want the logged-in session", me)
	}

	oldRefresh := jar[refreshCookieName]
	refreshed := sessionOf(send("POST", refreshCookiePath, "", ""))
	if jar[refreshCookieName] == oldRefresh || refreshed.CsrfToken != login.CsrfToken {
		t.Errorf("refresh did not rotate the cookie within the same session")
	}

	if rec := send("POST", "/api/v1/auth/logout", "", "wrong"); rec.Code != http.StatusForbidden {
		t.Fatalf("logout with a wrong CSRF token = %d, want 403", rec.Code)
	}
	accessBeforeLogout := jar[accessCookieName]
	if rec := send("POST", "/api/v1/auth/logout", "", login.CsrfToken); rec.Code != http.StatusNoContent {
		t.Fatalf("logout = %d; body %s", rec.Code, rec.Body)
	}
	if len(jar) != 0 {
		t.Errorf("cookies left after logout: %v", jar)
	}

	// A copy of the access token taken before logout no longer works.
	jar[accessCookieName] = accessBeforeLogout
	if rec := send("GET", "/api/v1/auth/me", "", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("/auth/me with a logged-out token = %d, want 401", rec.Code)
	}
}

// TestChangePasswordEndToEnd: changing the password over HTTP ends every session, the old
// password stops working and the new one logs in.
func TestChangePasswordEndToEnd(t *testing.T) {
	api := newAPI(t)
	hash, err := auth.HashPassword("ama old passphrase")
	if err != nil {
		t.Fatal(err)
	}
	staff := models.StaffUser{Name: "Ama", Phone: "+233270000009", PasswordHash: hash, Role: models.RoleStaff, IsActive: true}
	if err := testDB.Create(&staff).Error; err != nil {
		t.Fatal(err)
	}

	loginAs := func(password string) (*httptest.ResponseRecorder, map[string]string, string) {
		t.Helper()
		req := httptest.NewRequest("POST", "/api/v1/auth/login",
			strings.NewReader(`{"login":"0270000009","password":"`+password+`"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		api.router.ServeHTTP(rec, req)
		jar := map[string]string{}
		for _, c := range rec.Result().Cookies() {
			jar[c.Name] = c.Value
		}
		var s gen.AuthSession
		_ = json.Unmarshal(rec.Body.Bytes(), &s)
		return rec, jar, s.CsrfToken
	}
	send := func(method, path, body string, jar map[string]string, csrf string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if csrf != "" {
			req.Header.Set(csrfHeader, csrf)
		}
		req.AddCookie(&http.Cookie{Name: accessCookieName, Value: jar[accessCookieName]})
		rec := httptest.NewRecorder()
		api.router.ServeHTTP(rec, req)
		return rec
	}

	rec, laptop, csrf := loginAs("ama old passphrase")
	if rec.Code != http.StatusOK {
		t.Fatalf("login = %d; body %s", rec.Code, rec.Body)
	}
	_, phone, _ := loginAs("ama old passphrase")

	rec = send("POST", "/api/v1/auth/password", `{"currentPassword":"ama old passphrase","newPassword":"ama new passphrase"}`, laptop, csrf)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("change password = %d; body %s", rec.Code, rec.Body)
	}
	for name, jar := range map[string]map[string]string{"this device": laptop, "another device": phone} {
		if rec := send("GET", "/api/v1/auth/me", "", jar, ""); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s after the change: /auth/me = %d, want 401", name, rec.Code)
		}
	}
	if rec, _, _ := loginAs("ama old passphrase"); rec.Code != http.StatusUnauthorized {
		t.Errorf("login with the old password = %d, want 401", rec.Code)
	}
	if rec, _, _ := loginAs("ama new passphrase"); rec.Code != http.StatusOK {
		t.Errorf("login with the new password = %d; body %s", rec.Code, rec.Body)
	}
}
