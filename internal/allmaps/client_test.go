package allmaps

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func server(t *testing.T, status int, body string) *Client {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(http.StatusUnauthorized)
			w.Write([]byte(`{"error":{"code":"unauthorized","message":"Требуется токен Bearer."}}`))
			return
		}
		if r.Method != http.MethodGet || r.URL.Path != "/v1/status" {
			t.Errorf("запрос %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(status)
		w.Write([]byte(body))
	}))
	t.Cleanup(s.Close)
	return New(s.URL, "tok")
}

func TestStatusAndCheckTools(t *testing.T) {
	c := server(t, 200, `{"modules":[],"summary":"",
		"tools":[{"name":"route_optimize","available":true,"module":"valhalla"},
		         {"name":"route_links","available":true,"module":"yandex_links"},
		         {"name":"maps_link","available":false,"reason":"выключен в MAPS_MCP_DISABLE"},
		         {"name":"geocode","available":true,"module":"nominatim"}]}`)
	s, err := c.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckTools(s, []Requirement{{"route_optimize", ""}, {"route_links", "yandex_links"}}); err != nil {
		t.Fatalf("доступные инструменты: %v", err)
	}
	err = CheckTools(s, Required)
	if err == nil || !strings.Contains(err.Error(), "maps_link недоступен: выключен в MAPS_MCP_DISABLE") ||
		!strings.Contains(err.Error(), "geocode работает через модуль nominatim, нужен yandex_geocoder") ||
		!strings.Contains(err.Error(), "инструмента suggest нет") {
		t.Fatalf("ошибка %v", err)
	}
	err = CheckTools(s, []Requirement{{"route_optimize", ""}, {"nope", ""}})
	if err == nil || !strings.Contains(err.Error(), "инструмента nope нет") {
		t.Fatalf("ошибка %v", err)
	}
}

func TestErrorBody(t *testing.T) {
	c := server(t, 200, `{}`)
	c.token = "wrong"
	_, err := c.Status(context.Background())
	var e *Error
	if !errors.As(err, &e) || e.Code != "unauthorized" || e.Status != 401 {
		t.Fatalf("ошибка %#v", err)
	}
}

func TestNonJSONError(t *testing.T) {
	c := server(t, 502, `<html>Bad Gateway</html>`)
	_, err := c.Status(context.Background())
	if err == nil || !strings.Contains(err.Error(), "HTTP 502 без тела ошибки all-maps") {
		t.Fatalf("ошибка %v", err)
	}
}
