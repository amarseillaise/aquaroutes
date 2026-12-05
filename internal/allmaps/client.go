// Package allmaps is the HTTP client for all-maps. The contract is docs/all-maps-api.md.
package allmaps

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

type Client struct {
	base  string
	token string
	http  *http.Client
}

func New(base, token string) *Client {
	return &Client{base: base, token: token, http: &http.Client{Timeout: 30 * time.Second}}
}

// Error is an all-maps error. Code is the contract; Status is the HTTP status of the response.
type Error struct {
	Status   int      `json:"-"`
	Code     string   `json:"code"`
	Message  string   `json:"message"`
	Hint     string   `json:"hint"`
	PointIDs []string `json:"point_ids"`
}

func (e *Error) Error() string {
	s := fmt.Sprintf("%s (HTTP %d): %s", e.Code, e.Status, e.Message)
	if e.Hint != "" {
		s += " " + e.Hint
	}
	return s
}

type Status struct {
	Tools []ToolStatus `json:"tools"`
}

type ToolStatus struct {
	Name      string `json:"name"`
	Available bool   `json:"available"`
	Module    string `json:"module"`
	Reason    string `json:"reason"`
}

// Status calls GET /v1/status: which tools are available.
func (c *Client) Status(ctx context.Context) (Status, error) {
	var s Status
	return s, c.do(ctx, http.MethodGet, "/v1/status", nil, &s)
}

// Required lists the all-maps tools aquaroutes cannot work without and, where it matters, their module.
// geocode must be the Yandex geocoder: only it reports an exact house match.
// task_status is not listed separately: it exists whenever route_optimize does.
var Required = []Requirement{{"route_optimize", ""}, {"route_links", ""}, {"maps_link", ""}, {"geocode", "yandex_geocoder"}, {"suggest", "yandex_suggest"}}

// Requirement is a required tool; a non-empty Module is the module it must work through.
type Requirement struct{ Tool, Module string }

// CheckTools returns nil if all required tools are available through the required modules,
// otherwise what is missing and why.
func CheckTools(s Status, required []Requirement) error {
	byName := make(map[string]ToolStatus, len(s.Tools))
	for _, t := range s.Tools {
		byName[t.Name] = t
	}
	var errs []error
	for _, r := range required {
		name, module := r.Tool, r.Module
		t, ok := byName[name]
		switch {
		case !ok:
			errs = append(errs, fmt.Errorf("инструмента %s нет", name))
		case !t.Available:
			errs = append(errs, fmt.Errorf("инструмент %s недоступен: %s", name, t.Reason))
		case module != "" && t.Module != module:
			errs = append(errs, fmt.Errorf("инструмент %s работает через модуль %s, нужен %s", name, t.Module, module))
		}
	}
	return errors.Join(errs...)
}

func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("%s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		var e struct {
			Error *Error `json:"error"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&e); err != nil || e.Error == nil {
			return fmt.Errorf("%s %s: HTTP %d без тела ошибки all-maps", method, path, resp.StatusCode)
		}
		e.Error.Status = resp.StatusCode
		return e.Error
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("%s %s: разбор ответа: %w", method, path, err)
	}
	return nil
}
