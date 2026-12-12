package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const onePixelPNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="

func TestTrimVisionImageMovesPNGToEndpoint(t *testing.T) {
	verdict := json.RawMessage(`{"vision":{"question":{"image":"data:image/png;base64,` + onePixelPNG + `"}}}`)
	out := trimVisionImage(verdict, "abc123")
	if strings.Contains(string(out), "data:image") {
		t.Fatalf("inline image left in report: %s", out)
	}
	var doc struct {
		Vision struct {
			Question struct {
				Image string `json:"image"`
			} `json:"question"`
		} `json:"vision"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	if got := doc.Vision.Question.Image; got != "/api/reports/abc123/vision.png" {
		t.Fatalf("image = %q", got)
	}
	if png := visionPNG(verdict); len(png) == 0 {
		t.Fatal("image endpoint would have no bytes")
	}
}

func TestTrimVisionImagePopulatesURLFromSeedWithoutInlineBase64(t *testing.T) {
	verdict := json.RawMessage(`{"vision":{"question":{"tags":["版式:v2-20bar-sum","种子:12345"]}}}`)
	out := trimVisionImage(verdict, "deadbeefdeadbeefdeadbeefdeadbeef")
	var doc struct {
		Vision struct {
			Question struct {
				Image string `json:"image"`
			} `json:"question"`
		} `json:"vision"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	want := "/api/reports/deadbeefdeadbeefdeadbeefdeadbeef/vision.png"
	if doc.Vision.Question.Image != want {
		t.Fatalf("image = %q, want %q", doc.Vision.Question.Image, want)
	}
}

func TestPersistedVerdictOmitsBase64AndVisionEndpointRebuildsPNG(t *testing.T) {
	s, up, _, _ := testSetup(t)
	w := post(t, s, "/api/detect", Request{
		BaseURL:      up.URL + "/v1",
		Key:          "sk-test-vision",
		Model:        "claude-opus-5",
		Timeout:      10,
		IQVisionOnly: true,
	})
	if w.Code != http.StatusAccepted {
		t.Fatalf("start: %d %s", w.Code, w.Body.String())
	}
	var created struct {
		TaskID   string `json:"task_id"`
		ReportID string `json:"report_id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	_ = waitTask(t, s, created.TaskID)

	// Persisted verdict_json MUST NOT contain inline Base64 PNG data.
	rec, err := s.store.GetByReportID(created.ReportID)
	if err != nil {
		t.Fatalf("GetByReportID: %v", err)
	}
	if strings.Contains(string(rec.Verdict), "data:image/png;base64,") {
		t.Fatalf("persisted verdict_json still contains inline base64 PNG")
	}
	if !strings.Contains(string(rec.Verdict), "种子:") {
		t.Fatalf("persisted verdict_json missing vision chart seed tag: %s", string(rec.Verdict))
	}

	// Evict in-memory task so GET /api/reports/{id} and /vision.png must load from SQLite.
	s.mu.Lock()
	delete(s.tasks, created.ReportID)
	s.mu.Unlock()

	repResp := getJSON(t, s.Handler(), "/api/reports/"+created.ReportID)
	if repResp.Code != http.StatusOK {
		t.Fatalf("report %d %s", repResp.Code, repResp.Body.String())
	}
	wantURL := "/api/reports/" + created.ReportID + "/vision.png"
	if !strings.Contains(repResp.Body.String(), `"image":"`+wantURL+`"`) {
		t.Fatalf("report missing vision image endpoint URL: %s", repResp.Body.String())
	}

	imgReq := httptest.NewRequest(http.MethodGet, wantURL, nil)
	imgW := httptest.NewRecorder()
	s.Handler().ServeHTTP(imgW, imgReq)
	if imgW.Code != http.StatusOK {
		t.Fatalf("vision.png status=%d body=%s", imgW.Code, imgW.Body.String())
	}
	if ct := imgW.Header().Get("Content-Type"); ct != "image/png" {
		t.Fatalf("Content-Type = %q, want image/png", ct)
	}
	if cc := imgW.Header().Get("Cache-Control"); cc != "public, max-age=86400, immutable" {
		t.Fatalf("Cache-Control = %q, want public, max-age=86400, immutable", cc)
	}
	pngMagic := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}
	if !bytes.HasPrefix(imgW.Body.Bytes(), pngMagic) || imgW.Body.Len() < 1024 {
		t.Fatalf("invalid rebuilt PNG: len=%d", imgW.Body.Len())
	}
}
