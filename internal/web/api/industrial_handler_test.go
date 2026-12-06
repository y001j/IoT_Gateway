package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/y001j/IoT_Gateway/v3/internal/web/models"
)

func TestControlAccountIsScopedAndRevocable(t *testing.T) {
	r, svc := newTestRouter(t, nil)
	admin, viewer := tokenFor(t, svc, "admin"), tokenFor(t, svc, "viewer")
	const base = "/api/v1/system/control-accounts"
	const input = `{"username":"plant-automation","email":"plant@example.com","password":"regression-pass-123"}`
	if resp := do(t, r, http.MethodPost, base, viewer, input); resp.Code != http.StatusForbidden {
		t.Fatalf("viewer could create a platform account: %d", resp.Code)
	}
	resp := do(t, r, http.MethodPost, base, admin, input)
	if resp.Code != http.StatusCreated || bytes.Contains(resp.Body.Bytes(), []byte("regression-pass-123")) {
		t.Fatalf("invalid creation response: %d %s", resp.Code, resp.Body)
	}
	login, err := svc.Auth.Login(&models.LoginRequest{Username: "plant-automation", Password: "regression-pass-123"})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/v1/plugins", "/api/v1/system/config", "/api/v1/ws/realtime"} {
		if resp := do(t, r, http.MethodGet, path, login.Token, ""); resp.Code != http.StatusForbidden {
			t.Fatalf("platform account accessed %s: %d", path, resp.Code)
		}
	}
	if resp := do(t, r, http.MethodPost, "/api/v1/control/write", login.Token,
		`{"adapter":"x","device_id":"y","key":"z","value":true}`); resp.Code != http.StatusBadRequest {
		t.Fatalf("controller request without envelope was accepted: %d", resp.Code)
	}
	diag := do(t, r, http.MethodGet, "/api/v1/system/diagnostics", admin, "")
	if diag.Code != http.StatusOK || !json.Valid(diag.Body.Bytes()) || diag.Header().Get("Content-Disposition") == "" {
		t.Fatalf("invalid diagnostic export: %d %s", diag.Code, diag.Body)
	}
	if resp := do(t, r, http.MethodDelete, fmt.Sprintf("%s/%d", base, login.User.ID), admin, ""); resp.Code != http.StatusNoContent {
		t.Fatalf("cannot revoke platform account: %d %s", resp.Code, resp.Body)
	}
	if resp := do(t, r, http.MethodGet, "/api/v1/auth/profile", login.Token, ""); resp.Code != http.StatusUnauthorized {
		t.Fatalf("revoked platform account retained its session: %d", resp.Code)
	}
}
