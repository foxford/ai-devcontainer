package host

import (
	"bytes"
	"crypto/sha256"
	"crypto/x509"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDownloadProgressAndCachedArtifact(t *testing.T) {
	for _, known := range []bool{true, false} {
		t.Run(fmt.Sprint(known), func(t *testing.T) {
			data := strings.Repeat("x", 1<<20)
			asset := Artifact{URL: "https://release.test/orca", SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(data)))}
			var out bytes.Buffer
			options := downloadOptions{"Orca", &out, func(time.Duration) {}, time.Hour}
			calls := 0
			client := &http.Client{Transport: testTransport(func(*http.Request) (*http.Response, error) {
				calls++
				length := int64(-1)
				if known {
					length = int64(len(data))
				}
				return &http.Response{StatusCode: 200, ContentLength: length, Body: io.NopCloser(strings.NewReader(data))}, nil
			})}
			dest := filepath.Join(t.TempDir(), "orca")
			if err := downloadWithOptions(client, asset, dest, options); err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{"попытка 1/5", "МиБ/с", "проверка SHA-256 загруженного пакета", "SHA-256 подтверждён"} {
				if !strings.Contains(out.String(), want) {
					t.Fatalf("missing %q: %s", want, &out)
				}
			}
			want := "1.0 / 1.0 МиБ (100%)"
			if !known {
				want = "1.0 МиБ, размер неизвестен"
			}
			if !strings.Contains(out.String(), want) {
				t.Fatalf("missing %q: %s", want, &out)
			}
			out.Reset()
			if err := downloadWithOptions(client, asset, dest, options); err != nil || calls != 1 || !strings.Contains(out.String(), "использую сохранённый пакет") {
				t.Fatalf("cache: %v, %d calls, %s", err, calls, &out)
			}
		})
	}
}

func TestDownloadRetryPolicyAndAtomicReplacement(t *testing.T) {
	for _, kind := range []string{"truncated", "unexpected-eof", "connection-eof", "503", "429", "404", "checksum", "certificate", "exhausted"} {
		t.Run(kind, func(t *testing.T) {
			data := "verified release"
			asset := Artifact{URL: "https://release.test/orca", SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(data)))}
			dest := filepath.Join(t.TempDir(), "orca")
			if err := os.WriteFile(dest, []byte("previous release"), 0644); err != nil {
				t.Fatal(err)
			}
			calls, pauses := 0, 0
			client := &http.Client{Transport: testTransport(func(*http.Request) (*http.Response, error) {
				calls++
				if calls == 1 || kind == "exhausted" {
					switch kind {
					case "truncated":
						return &http.Response{StatusCode: 200, ContentLength: 100, Body: io.NopCloser(strings.NewReader("partial"))}, nil
					case "unexpected-eof", "exhausted":
						return &http.Response{StatusCode: 200, Body: io.NopCloser(io.MultiReader(strings.NewReader("partial"), downloadErrorReader{}))}, nil
					case "connection-eof":
						return nil, io.EOF
					case "503", "429", "404":
						status := map[string]int{"503": 503, "429": 429, "404": 404}[kind]
						return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(""))}, nil
					case "checksum":
						return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("corrupt"))}, nil
					case "certificate":
						return nil, x509.UnknownAuthorityError{}
					}
				}
				previous, err := os.ReadFile(dest)
				if err != nil || string(previous) != "previous release" {
					t.Errorf("unverified attempt replaced existing file: %q, %v", previous, err)
				}
				return &http.Response{StatusCode: 200, ContentLength: int64(len(data)), Body: io.NopCloser(strings.NewReader(data))}, nil
			})}
			var out bytes.Buffer
			err := downloadWithOptions(client, asset, dest, downloadOptions{"Orca", &out, func(time.Duration) { pauses++ }, time.Hour})
			wantCalls, wantData := 2, data
			switch kind {
			case "404", "checksum", "certificate":
				wantCalls, wantData = 1, "previous release"
			case "exhausted":
				wantCalls, wantData = 5, "previous release"
			}
			if (err != nil) != (wantData == "previous release") || calls != wantCalls || pauses != wantCalls-1 {
				t.Fatalf("err=%v calls=%d pauses=%d: %s", err, calls, pauses, &out)
			}
			got, readErr := os.ReadFile(dest)
			if readErr != nil || string(got) != wantData {
				t.Fatalf("result %q, %v", got, readErr)
			}
			partials, _ := filepath.Glob(filepath.Join(filepath.Dir(dest), ".download-*"))
			if len(partials) != 0 {
				t.Fatalf("left partial files: %v", partials)
			}
			if pauses > 0 && !strings.Contains(out.String(), "скачивание начнётся заново") {
				t.Fatalf("no retry explanation: %s", &out)
			}
		})
	}
}

type downloadErrorReader struct{}

func (downloadErrorReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

// The transport waits until the timer reports a blocked connection. No network
// or sleep is needed to verify that an idle transfer still produces status.
func TestDownloadReportsWhileWaitingForServer(t *testing.T) {
	out := &waitingDownloadOutput{reported: make(chan struct{}), match: "ожидание ответа сервера"}
	asset := Artifact{URL: "https://release.test/orca", SHA256: fmt.Sprintf("%x", sha256.Sum256(nil))}
	client := &http.Client{Transport: testTransport(func(*http.Request) (*http.Response, error) {
		select {
		case <-out.reported:
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(""))}, nil
		case <-time.After(5 * time.Second):
			return nil, fmt.Errorf("no connection status received")
		}
	})}
	if err := downloadWithOptions(client, asset, filepath.Join(t.TempDir(), "orca"), downloadOptions{"Orca", out, func(time.Duration) {}, time.Millisecond}); err != nil {
		t.Fatal(err)
	}
}

func TestDownloadReportsWhileBodyIsStalled(t *testing.T) {
	out := &waitingDownloadOutput{reported: make(chan struct{}), match: "размер неизвестен"}
	asset := Artifact{URL: "https://release.test/orca", SHA256: fmt.Sprintf("%x", sha256.Sum256(nil))}
	client := &http.Client{Transport: testTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, ContentLength: -1, Body: io.NopCloser(waitingDownloadReader{out.reported})}, nil
	})}
	if err := downloadWithOptions(client, asset, filepath.Join(t.TempDir(), "orca"), downloadOptions{"Orca", out, func(time.Duration) {}, time.Millisecond}); err != nil {
		t.Fatal(err)
	}
}

type waitingDownloadReader struct{ reported <-chan struct{} }

func (r waitingDownloadReader) Read([]byte) (int, error) {
	select {
	case <-r.reported:
		return 0, io.EOF
	case <-time.After(5 * time.Second):
		return 0, fmt.Errorf("no transfer status received")
	}
}

type waitingDownloadOutput struct {
	reported chan struct{}
	match    string
}

func (w *waitingDownloadOutput) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte(w.match)) {
		select {
		case <-w.reported:
		default:
			close(w.reported)
		}
	}
	return len(p), nil
}
