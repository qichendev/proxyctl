package manager

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

const DefaultTestURL = "https://www.gstatic.com/generate_204"

func apiClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		// Never route localhost Clash API calls through proxy env vars.
		Transport: &http.Transport{Proxy: nil},
	}
}

func apiRequest(c Config, method, path string, body []byte, timeout time.Duration) (*http.Response, error) {
	addr := c.APIAddr()
	if addr == "" {
		return nil, errors.New("clash_api controller not configured")
	}
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, "http://"+addr+path, reader)
	if err != nil {
		return nil, err
	}
	if sec := c.APISecret(); sec != "" {
		req.Header.Set("Authorization", "Bearer "+sec)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return apiClient(timeout).Do(req)
}

// SelectNode hot-switches the active outbound on the running sing-box selector via Clash API.
func SelectNode(c Config, tag string) error {
	payload, err := json.Marshal(map[string]string{"name": tag})
	if err != nil {
		return err
	}
	resp, err := apiRequest(c, http.MethodPut, "/proxies/"+url.PathEscape(SelectorTag), payload, 3*time.Second)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("clash API select failed (HTTP %d): %s", resp.StatusCode, string(bytes.TrimSpace(msg)))
	}
	return nil
}

// CurrentNode queries the currently selected outbound from the running sing-box selector.
func CurrentNode(c Config) (string, error) {
	resp, err := apiRequest(c, http.MethodGet, "/proxies/"+url.PathEscape(SelectorTag), nil, 2*time.Second)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("clash API query failed (HTTP %d)", resp.StatusCode)
	}
	var out struct {
		Now string `json:"now"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&out); err != nil {
		return "", err
	}
	if out.Now == "" {
		return "", errors.New("empty selector state")
	}
	return out.Now, nil
}

// TestDelay measures round-trip latency in milliseconds for a specific outbound via sing-box Clash API.
func TestDelay(c Config, tag, testURL string, timeoutMs int) (int, error) {
	if testURL == "" {
		testURL = DefaultTestURL
	}
	if timeoutMs <= 0 {
		timeoutMs = 5000
	}
	q := url.Values{}
	q.Set("url", testURL)
	q.Set("timeout", strconv.Itoa(timeoutMs))
	path := "/proxies/" + url.PathEscape(tag) + "/delay?" + q.Encode()
	httpTimeout := time.Duration(timeoutMs)*time.Millisecond + 2*time.Second
	resp, err := apiRequest(c, http.MethodGet, path, nil, httpTimeout)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusOK {
		var apiErr struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(body, &apiErr) == nil && apiErr.Message != "" {
			return 0, errors.New(apiErr.Message)
		}
		return 0, fmt.Errorf("delay test failed (HTTP %d)", resp.StatusCode)
	}
	var res struct {
		Delay int `json:"delay"`
	}
	if err := json.Unmarshal(body, &res); err != nil {
		return 0, err
	}
	return res.Delay, nil
}
