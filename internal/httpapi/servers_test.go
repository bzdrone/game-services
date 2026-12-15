package httpapi_test

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"gameservices/internal/app"
)

func (h *harness) doFrom(remoteAddr, method, path, token string, body any) (int, map[string]any) {
	h.t.Helper()
	var raw string
	if body != nil {
		b, _ := json.Marshal(body)
		raw = string(b)
	}
	return h.doRawFrom(remoteAddr, method, path, token, raw)
}

func (h *harness) doRawFrom(remoteAddr, method, path, token, body string) (int, map[string]any) {
	h.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.RemoteAddr = remoteAddr
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	var out map[string]any
	if rec.Body.Len() > 0 {
		_ = json.NewDecoder(bytes.NewReader(rec.Body.Bytes())).Decode(&out)
	}
	return rec.Code, out
}

func TestServersUnavailableWhenNil(t *testing.T) {
	h := newHarness(t, func(s *app.Settings) {
		s.Servers = nil
	})
	token := h.createPlayer()["access_token"].(string)
	routes := []struct {
		method, path string
		body         any
	}{
		{"POST", "/v1/servers", map[string]any{"service": "townsweep.1", "address": "192.168.1.10", "port": 6869}},
		{"GET", "/v1/servers?service=townsweep.1", nil},
		{"DELETE", "/v1/servers/s_abcd", nil},
		{"PUT", "/v1/servers/s_abcd/wan-port", map[string]any{"port": 7000}},
		{"DELETE", "/v1/servers/s_abcd/wan-port", nil},
	}
	for _, r := range routes {
		status, out := h.doFrom("203.0.113.5", r.method, r.path, token, r.body)
		if status != 503 || errorCode(out) != "servers_unavailable" {
			t.Errorf("%s %s: got %d %v, want 503 servers_unavailable", r.method, r.path, status, out)
		}
	}
}

func TestServerDirectWANAndSearch(t *testing.T) {
	h := newHarness(t)
	tokenA := h.createPlayer()["access_token"].(string)
	tokenB := h.createPlayer()["access_token"].(string)

	// Bare IP (API Gateway SourceIP shape).
	status, out := h.doFrom("198.51.100.10", "POST", "/v1/servers", tokenA, map[string]any{
		"service":      "townsweep.1",
		"address":      "198.51.100.10",
		"port":         6869,
		"display_name": "Public Dedicated",
		"players":      2,
		"max_players":  8,
		"region":       "na-east",
	})
	if status != 200 || out["reach"] != "wan" || out["wan_address"] != "198.51.100.10" || out["wan_port"] != 6869.0 {
		t.Fatalf("direct WAN register: %d %v", status, out)
	}
	if _, hasLAN := out["lan_address"]; hasLAN {
		t.Fatalf("direct WAN response should omit lan_address: %v", out)
	}
	if _, hasPort := out["port"]; hasPort {
		t.Fatalf("direct WAN response should omit internal port: %v", out)
	}

	// Another client (with host:port RemoteAddr shape) finds it.
	status, list := h.doFrom("203.0.113.99:54321", "GET", "/v1/servers?service=townsweep.1", tokenB, nil)
	if status != 200 {
		t.Fatalf("search: %d %v", status, list)
	}
	srvs, _ := list["servers"].([]any)
	if len(srvs) != 1 {
		t.Fatalf("expected 1 server, got %v", list)
	}
	entry := srvs[0].(map[string]any)
	if entry["address"] != "198.51.100.10" || entry["port"] != 6869.0 || entry["reach"] != "wan" || entry["region"] != "na-east" {
		t.Fatalf("unexpected listing: %v", entry)
	}
}

func TestServerLANWANPortLoopbackAndDelete(t *testing.T) {
	h := newHarness(t)
	p1 := h.createPlayer()
	p2 := h.createPlayer()
	token1 := p1["access_token"].(string)
	token2 := p2["access_token"].(string)

	// Register NAT'd server behind 203.0.113.5.
	status, reg := h.doFrom("203.0.113.5", "POST", "/v1/servers", token1, map[string]any{
		"service":      "townsweep.1",
		"address":      "192.168.1.10",
		"port":         6869,
		"display_name": "Alice Home",
		"players":      1,
		"max_players":  4,
		"region":       "na-west",
	})
	if status != 200 || reg["reach"] != "lan" || reg["lan_address"] != "192.0168.1.10" && reg["lan_address"] != "192.168.1.10" {
		if status != 200 || reg["reach"] != "lan" || reg["lan_address"] != "192.168.1.10" || reg["port"] != 6869.0 {
			t.Fatalf("LAN register: %d %v", status, reg)
		}
	}
	id := reg["server_id"].(string)

	// Same public IP sees it; external IP does not.
	_, sameIP := h.doFrom("203.0.113.5:41000", "GET", "/v1/servers?service=townsweep.1", token2, nil)
	if len(sameIP["servers"].([]any)) != 1 {
		t.Fatalf("same-IP search: %v", sameIP)
	}
	_, extIP := h.doFrom("198.51.100.44", "GET", "/v1/servers?service=townsweep.1", token2, nil)
	if len(extIP["servers"].([]any)) != 0 {
		t.Fatalf("external search should be empty: %v", extIP)
	}

	// Owner enables WAN port forwarding on port 7000.
	status, wanReg := h.doFrom("203.0.113.5", "PUT", "/v1/servers/"+id+"/wan-port", token1, map[string]any{"port": 7000})
	if status != 200 || wanReg["reach"] != "lan+wan" || wanReg["wan_address"] != "203.0.113.5" || wanReg["wan_port"] != 7000.0 {
		t.Fatalf("PUT wan-port: %d %v", status, wanReg)
	}

	// External client now sees public_ip:7000 (wan); same-LAN client still gets 192.168.1.10:6869 (lan).
	_, extIP = h.doFrom("198.51.100.44", "GET", "/v1/servers?service=townsweep.1", token2, nil)
	extEntry := extIP["servers"].([]any)[0].(map[string]any)
	if extEntry["address"] != "203.0.113.5" || extEntry["port"] != 7000.0 || extEntry["reach"] != "wan" {
		t.Fatalf("external listing: %v", extEntry)
	}
	_, sameIP = h.doFrom("203.0.113.5", "GET", "/v1/servers?service=townsweep.1", token2, nil)
	lanEntry := sameIP["servers"].([]any)[0].(map[string]any)
	if lanEntry["address"] != "192.168.1.10" || lanEntry["port"] != 6869.0 || lanEntry["reach"] != "lan" {
		t.Fatalf("same-LAN listing: %v", lanEntry)
	}

	// Search filters (region, has_space, q).
	_, filtered := h.doFrom("198.51.100.44", "GET", "/v1/servers?service=townsweep.1&region=na-west&has_space=true&q=home", token2, nil)
	if len(filtered["servers"].([]any)) != 1 {
		t.Fatalf("filtered search: %v", filtered)
	}
	_, wrongRegion := h.doFrom("198.51.100.44", "GET", "/v1/servers?service=townsweep.1&region=eu", token2, nil)
	if len(wrongRegion["servers"].([]any)) != 0 {
		t.Fatalf("wrong region should be empty: %v", wrongRegion)
	}

	// Clear WAN port -> back to lan.
	status, cleared := h.doFrom("203.0.113.5", "DELETE", "/v1/servers/"+id+"/wan-port", token1, nil)
	if status != 200 || cleared["reach"] != "lan" {
		t.Fatalf("DELETE wan-port: %d %v", status, cleared)
	}
	_, extIP = h.doFrom("198.51.100.44", "GET", "/v1/servers?service=townsweep.1", token2, nil)
	if len(extIP["servers"].([]any)) != 0 {
		t.Fatalf("external search after clear: %v", extIP)
	}

	// Optional wan_port directly on POST /v1/servers.
	status, withWP := h.doFrom("203.0.113.5", "POST", "/v1/servers", token1, map[string]any{
		"service":  "townsweep.1",
		"address":  "192.168.1.10",
		"port":     6869,
		"wan_port": 7001,
	})
	if status != 200 || withWP["reach"] != "lan+wan" || withWP["wan_port"] != 7001.0 {
		t.Fatalf("POST with wan_port: %d %v", status, withWP)
	}

	// DELETE /v1/servers/{id} removes it.
	status, _ = h.doFrom("203.0.113.5", "DELETE", "/v1/servers/"+id, token1, nil)
	if status != 204 {
		t.Fatalf("DELETE server: %d", status)
	}
	_, sameIP = h.doFrom("203.0.113.5", "GET", "/v1/servers?service=townsweep.1", token2, nil)
	if len(sameIP["servers"].([]any)) != 0 {
		t.Fatalf("expected empty after delete: %v", sameIP)
	}

	// Re-register and verify DELETE /v1/me cleans up servers too.
	status, _ = h.doFrom("203.0.113.5", "POST", "/v1/servers", token1, map[string]any{
		"service": "townsweep.1", "address": "192.168.1.10", "port": 6869,
	})
	if status != 200 {
		t.Fatalf("re-register: %d", status)
	}
	if status, _ := h.doFrom("203.0.113.5", "DELETE", "/v1/me", token1, nil); status != 204 {
		t.Fatalf("DELETE /v1/me: %d", status)
	}
	_, sameIP = h.doFrom("203.0.113.5", "GET", "/v1/servers?service=townsweep.1", token2, nil)
	if len(sameIP["servers"].([]any)) != 0 {
		t.Fatalf("expected empty after DELETE /v1/me: %v", sameIP)
	}
}

func TestBadServerRequestsNeverReachStorage(t *testing.T) {
	h := newHarness(t)
	token := h.createPlayer()["access_token"].(string)
	before := h.store.calls.Load() + h.servers.calls.Load()

	cases := []struct {
		name, remote, method, path, token, body, code string
		want                                          int
	}{
		{"missing token", "203.0.113.5", "POST", "/v1/servers", "", `{"service":"townsweep.1","address":"192.168.1.10","port":6869}`, "missing_token", 401},
		{"missing fields", "203.0.113.5", "POST", "/v1/servers", token, `{"service":"townsweep.1"}`, "invalid_json", 400},
		{"unknown field", "203.0.113.5", "POST", "/v1/servers", token, `{"service":"townsweep.1","address":"192.168.1.10","port":6869,"extra":1}`, "invalid_json", 400},
		{"oversized body", "203.0.113.5", "POST", "/v1/servers", token, `{"service":"` + strings.Repeat("a", 5000) + `","address":"192.168.1.10","port":6869}`, "body_too_large", 413},
		{"bad service", "203.0.113.5", "POST", "/v1/servers", token, `{"service":"Bad!","address":"192.168.1.10","port":6869}`, "invalid_service", 400},
		{"loopback address", "203.0.113.5", "POST", "/v1/servers", token, `{"service":"townsweep.1","address":"127.0.0.1","port":6869}`, "invalid_address", 400},
		{"spoofed public ip", "203.0.113.5", "POST", "/v1/servers", token, `{"service":"townsweep.1","address":"198.51.100.1","port":6869}`, "invalid_address", 400},
		{"ipv6 source ip", "[2001:db8::1]:1234", "POST", "/v1/servers", token, `{"service":"townsweep.1","address":"192.168.1.10","port":6869}`, "ipv4_required", 400},
		{"bad port", "203.0.113.5", "POST", "/v1/servers", token, `{"service":"townsweep.1","address":"192.168.1.10","port":0}`, "invalid_port", 400},
		{"bad region", "203.0.113.5", "POST", "/v1/servers", token, `{"service":"townsweep.1","address":"192.168.1.10","port":6869,"region":"mars"}`, "invalid_region", 400},
		{"bad players", "203.0.113.5", "POST", "/v1/servers", token, `{"service":"townsweep.1","address":"192.168.1.10","port":6869,"players":5,"max_players":4}`, "invalid_players", 400},
		{"search missing service", "203.0.113.5", "GET", "/v1/servers", token, "", "invalid_query", 400},
		{"search unknown param", "203.0.113.5", "GET", "/v1/servers?service=townsweep.1&reach=wan", token, "", "invalid_query", 400},
		{"search bad has_space", "203.0.113.5", "GET", "/v1/servers?service=townsweep.1&has_space=yes", token, "", "invalid_query", 400},
		{"search bad region", "203.0.113.5", "GET", "/v1/servers?service=townsweep.1&region=mars", token, "", "invalid_region", 400},
		{"search ipv6 source", "[::1]:1234", "GET", "/v1/servers?service=townsweep.1", token, "", "ipv4_required", 400},
		{"put wan-port bad id", "203.0.113.5", "PUT", "/v1/servers/bad/wan-port", token, `{"port":7000}`, "invalid_server_id", 400},
		{"put wan-port missing port", "203.0.113.5", "PUT", "/v1/servers/s_abcd/wan-port", token, `{}`, "invalid_json", 400},
		{"delete bad id", "203.0.113.5", "DELETE", "/v1/servers/bad", token, "", "invalid_server_id", 400},
	}

	for _, tc := range cases {
		status, out := h.doRawFrom(tc.remote, tc.method, tc.path, tc.token, tc.body)
		if status != tc.want || errorCode(out) != tc.code {
			t.Errorf("%s: got %d %v, want %d %s", tc.name, status, out, tc.want, tc.code)
		}
	}
	if after := h.store.calls.Load() + h.servers.calls.Load(); after != before {
		t.Fatalf("bad server requests made %d storage calls", after-before)
	}
}
