package manager

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

// ControlState describes the running proxyctl serve loopback control endpoint.
type ControlState struct {
	Addr        string `json:"addr"`
	Token       string `json:"token"`
	PID         int    `json:"pid"`
	Elevated    bool   `json:"elevated"`
	CoreRunning bool   `json:"core_running,omitempty"`
	LastError   string `json:"last_error,omitempty"`
}

func newControlToken() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func ReadControl() (ControlState, error) {
	b, err := os.ReadFile(ControlPath())
	if err != nil {
		return ControlState{}, err
	}
	var st ControlState
	if err := json.Unmarshal(b, &st); err != nil {
		return ControlState{}, err
	}
	if st.Addr == "" || st.Token == "" || st.PID <= 0 {
		return ControlState{}, errors.New("invalid control state")
	}
	return st, nil
}

func WriteControl(st ControlState) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	staged, err := Stage(ControlPath(), b)
	if err != nil {
		return err
	}
	defer os.Remove(staged)
	if err := os.Rename(staged, ControlPath()); err != nil {
		return err
	}
	ChownToConfigOwner(ControlPath())
	return nil
}

func RemoveControl() {
	_ = os.Remove(ControlPath())
}

func controlRequest(st ControlState, method, path string, timeout time.Duration) ([]byte, error) {
	req, err := http.NewRequest(method, "http://"+st.Addr+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+st.Token)
	resp, err := apiClient(timeout).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusOK {
		msg := strings.TrimSpace(string(body))
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return nil, errors.New(msg)
	}
	return body, nil
}

// ControlHealth queries the running supervisor's loopback control endpoint.
func ControlHealth() (ControlState, bool) {
	st, err := ReadControl()
	if err != nil {
		return ControlState{}, false
	}
	body, err := controlRequest(st, http.MethodGet, "/health", 1500*time.Millisecond)
	if err != nil {
		return ControlState{}, false
	}
	var live struct {
		OK          bool   `json:"ok"`
		PID         int    `json:"pid"`
		Elevated    bool   `json:"elevated"`
		CoreRunning bool   `json:"core_running"`
		LastError   string `json:"last_error"`
	}
	if json.Unmarshal(body, &live) == nil && live.OK {
		if live.PID > 0 {
			st.PID = live.PID
		}
		st.Elevated = live.Elevated
		st.CoreRunning = live.CoreRunning
		st.LastError = live.LastError
		return st, true
	}
	return st, true
}

// ControlReload asks the running supervisor to validate and reload sing-box in-place.
func ControlReload() error {
	st, err := ReadControl()
	if err != nil {
		return errors.New("proxyctl supervisor is not running")
	}
	_, err = controlRequest(st, http.MethodPost, "/reload", 15*time.Second)
	return err
}

// ControlStop asks the running supervisor (user or elevated) to shut down cleanly.
func ControlStop() error {
	st, err := ReadControl()
	if err != nil {
		return errors.New("proxyctl supervisor is not running")
	}
	_, err = controlRequest(st, http.MethodPost, "/stop", 10*time.Second)
	if err != nil {
		// If the server closed immediately while exiting, verify it actually stopped.
		time.Sleep(250 * time.Millisecond)
		if _, alive := ControlHealth(); !alive {
			return nil
		}
		return err
	}
	return nil
}

// StartControlServer starts an authenticated loopback HTTP control server on an ephemeral port.
func StartControlServer(onHealth func() (bool, string), onReload func() error, onStop func()) (func(), error) {
	token, err := newControlToken()
	if err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	elevated := IsElevated()
	st := ControlState{
		Addr:     ln.Addr().String(),
		Token:    token,
		PID:      os.Getpid(),
		Elevated: elevated,
	}
	if err := WriteControl(st); err != nil {
		ln.Close()
		return nil, err
	}

	authorized := func(r *http.Request) bool {
		got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		return len(got) == len(token) && subtle.ConstantTimeCompare([]byte(got), []byte(token)) == 1
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		if !authorized(r) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		coreRunning, lastErr := true, ""
		if onHealth != nil {
			coreRunning, lastErr = onHealth()
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":           true,
			"pid":          os.Getpid(),
			"elevated":     elevated,
			"core_running": coreRunning,
			"last_error":   lastErr,
		})
	})
	mux.HandleFunc("/reload", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !authorized(r) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if err := onReload(); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("/stop", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !authorized(r) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("stopping\n"))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		go onStop()
	})

	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		_ = srv.Serve(ln)
	}()

	cleanup := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
		RemoveControl()
	}
	return cleanup, nil
}
