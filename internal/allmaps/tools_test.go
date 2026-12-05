package allmaps

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"aquaroutes/internal/geo"
	"aquaroutes/internal/maps"
)

// fake is an all-maps server: the expected request body and the reply for each path.
func fake(t *testing.T, routes map[string]struct {
	wantBody string
	status   int
	reply    string
}) *Client {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rt, ok := routes[r.URL.Path]
		if !ok || r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer tok" || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("неожиданный запрос %s %s", r.Method, r.URL.Path)
			w.WriteHeader(500)
			return
		}
		b, _ := io.ReadAll(r.Body)
		var got, want any
		json.Unmarshal(b, &got)
		json.Unmarshal([]byte(rt.wantBody), &want)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: тело\n%s\nожидалось\n%s", r.URL.Path, b, rt.wantBody)
		}
		w.WriteHeader(rt.status)
		w.Write([]byte(rt.reply))
	}))
	t.Cleanup(s.Close)
	return New(s.URL, "tok")
}

type route = struct {
	wantBody string
	status   int
	reply    string
}

func TestStartOptimizeAndTask(t *testing.T) {
	ctx := context.Background()
	c := fake(t, map[string]route{
		"/v1/route_optimize": {`{"depot":{"lat":55.5,"lon":37.7},"points":[{"id":"p1","lat":54.7,"lon":38.1}],"mode":"truck","truck":{"weight_t":10}}`,
			202, `{"task_id":"t1","status":"working"}`},
		"/v1/task_status": {`{"task_id":"t1"}`, 200, `{"task_id":"t1","status":"completed","result":{"order":["p1"],
			"legs":[{"from":"depot","to":"p1","distance_m":95194,"duration_s":4370},{"from":"p1","to":"depot","distance_m":95448,"duration_s":4564}],
			"total":{"distance_m":190642,"duration_s":8934},"optimal":true,"source":"valhalla","attribution":"© участники OpenStreetMap"}}`},
	})
	id, err := c.StartOptimize(ctx, geo.Point{Lat: 55.5, Lon: 37.7}, []maps.Stop{{ID: "p1", Point: geo.Point{Lat: 54.7, Lon: 38.1}}}, 10)
	if err != nil || id != "t1" {
		t.Fatalf("старт: %q %v", id, err)
	}
	st, err := c.Task(ctx, "t1")
	if err != nil || st.Route == nil {
		t.Fatalf("статус: %+v %v", st, err)
	}
	want := maps.Route{Order: []string{"p1"}, DistanceM: 190642, DurationS: 8934, Attribution: "© участники OpenStreetMap",
		Legs: []maps.Leg{{From: "depot", To: "p1", DistanceM: 95194, DurationS: 4370}, {From: "p1", To: "depot", DistanceM: 95448, DurationS: 4564}}}
	if !reflect.DeepEqual(*st.Route, want) {
		t.Fatalf("маршрут %+v", *st.Route)
	}
}

func TestTaskStates(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		status int
		reply  string
		check  func(maps.TaskState, error) bool
	}{
		"working": {200, `{"task_id":"t","status":"working"}`, func(s maps.TaskState, err error) bool {
			return err == nil && s.Route == nil && s.Failed == nil
		}},
		"failed": {200, `{"task_id":"t","status":"failed","error":{"code":"no_route","message":"нет пути","point_ids":["p2"]}}`,
			func(s maps.TaskState, err error) bool {
				return err == nil && s.Failed != nil && s.Failed.Code == "no_route" && s.Failed.PointIDs[0] == "p2"
			}},
		"not_found": {404, `{"error":{"code":"not_found","message":"Расчёт не найден."}}`, func(_ maps.TaskState, err error) bool {
			return errors.Is(err, maps.ErrTaskNotFound)
		}},
		"сбой": {502, `{"error":{"code":"provider_unavailable","message":"сервис вернул HTTP 503."}}`, func(_ maps.TaskState, err error) bool {
			var e *Error
			return errors.As(err, &e) && e.Code == "provider_unavailable" && !errors.Is(err, maps.ErrTaskNotFound)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			c := fake(t, map[string]route{"/v1/task_status": {`{"task_id":"t"}`, tc.status, tc.reply}})
			st, err := c.Task(ctx, "t")
			if !tc.check(st, err) {
				t.Fatalf("%+v %v", st, err)
			}
		})
	}
}

func TestLinks(t *testing.T) {
	ctx := context.Background()
	c := fake(t, map[string]route{
		"/v1/route_links": {`{"points":[{"lat":1,"lon":2},{"lat":3,"lon":4}]}`, 200,
			`{"links":[{"url":"https://yandex.ru/maps/?rtext=1,2~3,4&rtt=auto","from_index":0,"to_index":1}],"max_points_per_link":20}`},
		"/v1/maps_link": {`{"action":"search","text":"Тверь"}`, 200, `{"url":"https://yandex.ru/maps/?text=Тверь"}`},
	})
	links, err := c.RouteLinks(ctx, []geo.Point{{Lat: 1, Lon: 2}, {Lat: 3, Lon: 4}})
	if err != nil || len(links) != 1 || links[0].To != 1 || links[0].URL == "" {
		t.Fatalf("ссылки %+v %v", links, err)
	}
	u, err := c.SearchLink(ctx, "Тверь")
	if err != nil || u != "https://yandex.ru/maps/?text=Тверь" {
		t.Fatalf("поиск %q %v", u, err)
	}
}

func TestGeocode(t *testing.T) {
	ctx := context.Background()
	c := fake(t, map[string]route{
		"/v1/geocode": {`{"query":"Бронницы, Льва Толстого ул, 16","limit":10}`, 200,
			`{"results":[{"name":"улица Льва Толстого, 16","kind":"house","precision":"exact","point":{"lat":55.414761,"lon":38.264072}},
			             {"name":"Земляничная улица","kind":"street","precision":"street","point":{"lat":61.31467,"lon":73.287157}}],
			  "source":"yandex_geocoder","attribution":"© Яндекс"}`},
	})
	got, err := c.Geocode(ctx, "Бронницы, Льва Толстого ул, 16")
	want := []maps.Place{{Point: geo.Point{Lat: 55.414761, Lon: 38.264072}, Exact: true}, {Point: geo.Point{Lat: 61.31467, Lon: 73.287157}}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v %v", got, err)
	}

	// Nominatim has no precision: the exact-house rule cannot work, so it is an error.
	c = fake(t, map[string]route{
		"/v1/geocode": {`{"query":"x","limit":10}`, 200, `{"results":[{"precision":null,"point":{"lat":1,"lon":2}}]}`},
	})
	if _, err := c.Geocode(ctx, "x"); err == nil {
		t.Fatal("ответ без precision принят")
	}
}

func TestOrgsAndLocate(t *testing.T) {
	ctx := context.Background()
	c := fake(t, map[string]route{
		"/v1/suggest": {`{"text":"Газпромнефть-центр Н.Новгород=229 607800, Лукояновский р-н","types":["biz"],"limit":10}`, 200,
			`{"results":[{"title":"Отделение почтовой связи № 607800","tags":["business","post office"],"uri":"ymapsbm1://org?oid=1046977569"},
			             {"title":"Газпромнефть","tags":["business","gasstation"],"uri":"ymapsbm1://org?oid=1314692502"}],
			  "source":"yandex_suggest","attribution":"© Яндекс"}`},
		"/v1/geocode": {`{"uri":"ymapsbm1://org?oid=1314692502"}`, 200,
			`{"results":[{"name":"Газпромнефть","kind":"house","precision":"other","point":{"lat":55.022875,"lon":44.50224}}]}`},
	})
	orgs, err := c.Orgs(ctx, "Газпромнефть-центр Н.Новгород=229 607800, Лукояновский р-н")
	want := []maps.Org{{Tags: []string{"business", "post office"}, URI: "ymapsbm1://org?oid=1046977569"},
		{Tags: []string{"business", "gasstation"}, URI: "ymapsbm1://org?oid=1314692502"}}
	if err != nil || !reflect.DeepEqual(orgs, want) {
		t.Fatalf("%+v %v", orgs, err)
	}
	if p, err := c.Locate(ctx, "ymapsbm1://org?oid=1314692502"); err != nil || p != (geo.Point{Lat: 55.022875, Lon: 44.50224}) {
		t.Fatalf("%+v %v", p, err)
	}

	// all-maps without uri in suggestions: Locate would have nothing to resolve, so it is an error.
	c = fake(t, map[string]route{
		"/v1/suggest": {`{"text":"x","types":["biz"],"limit":10}`, 200, `{"results":[{"title":"АЗС","tags":["gasstation"]}]}`},
		"/v1/geocode": {`{"uri":"u"}`, 200, `{"results":[]}`},
	})
	if _, err := c.Orgs(ctx, "x"); err == nil || !strings.Contains(err.Error(), "нет uri") {
		t.Fatalf("подсказка без uri: %v", err)
	}
	if _, err := c.Locate(ctx, "u"); err == nil || !strings.Contains(err.Error(), "объектов 0") {
		t.Fatalf("пустой ответ по uri: %v", err)
	}
}
