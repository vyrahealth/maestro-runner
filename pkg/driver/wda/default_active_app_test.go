package wda

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
)

// recordingServer answers every WDA call and keeps each POST body by path.
func recordingServer(t *testing.T) (*Client, func(string) map[string]interface{}) {
	t.Helper()
	var mu sync.Mutex
	bodies := map[string]map[string]interface{}{}
	server := mockWDAServer(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			raw, _ := io.ReadAll(r.Body)
			var body map[string]interface{}
			_ = json.Unmarshal(raw, &body)
			mu.Lock()
			bodies[r.URL.Path] = body
			mu.Unlock()
		}
		jsonResponse(w, map[string]interface{}{"value": map[string]interface{}{"sessionId": "s1"}})
	})
	t.Cleanup(server.Close)
	client := &Client{baseURL: server.URL, httpClient: http.DefaultClient}
	return client, func(suffix string) map[string]interface{} {
		mu.Lock()
		defer mu.Unlock()
		for path, body := range bodies {
			if strings.HasSuffix(path, suffix) {
				return body
			}
		}
		return nil
	}
}

func TestCreateSessionWithoutTheSwitchSendsNoDefaultActiveApp(t *testing.T) {
	client, body := recordingServer(t)
	if err := client.CreateSession("com.example.app", ""); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	settings, _ := body("/appium/settings")["settings"].(map[string]interface{})
	if _, ok := settings["defaultActiveApplication"]; ok {
		t.Error("defaultActiveApplication sent without MAESTRO_WDA_DEFAULT_ACTIVE_APP")
	}
}

func TestCreateSessionSetsTheDefaultActiveApp(t *testing.T) {
	t.Setenv("MAESTRO_WDA_DEFAULT_ACTIVE_APP", "com.example.sheet")
	client, body := recordingServer(t)
	if err := client.CreateSession("com.example.app", ""); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	settings, _ := body("/appium/settings")["settings"].(map[string]interface{})
	if settings["defaultActiveApplication"] != "com.example.sheet" {
		t.Errorf("settings = %v, want defaultActiveApplication=com.example.sheet", settings)
	}
	if settings["snapshotMaxDepth"] == nil {
		t.Error("snapshotMaxDepth is no longer sent with it")
	}
}
