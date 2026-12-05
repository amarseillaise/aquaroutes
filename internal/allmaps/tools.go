package allmaps

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"aquaroutes/internal/geo"
	"aquaroutes/internal/maps"
)

var _ maps.Maps = (*Client)(nil)

type stopJSON struct {
	ID  string  `json:"id"`
	Lat float64 `json:"lat"`
	Lon float64 `json:"lon"`
}

// StartOptimize calls POST /v1/route_optimize: starts an async task, replies 202 with task_id.
func (c *Client) StartOptimize(ctx context.Context, depot geo.Point, stops []maps.Stop, truckT float64) (string, error) {
	body := struct {
		Depot  geo.Point  `json:"depot"`
		Points []stopJSON `json:"points"`
		Mode   string     `json:"mode"`
		Truck  struct {
			WeightT float64 `json:"weight_t"`
		} `json:"truck"`
	}{Depot: depot, Mode: "truck"}
	body.Truck.WeightT = truckT
	for _, s := range stops {
		body.Points = append(body.Points, stopJSON{s.ID, s.Lat, s.Lon})
	}
	var out struct {
		TaskID string `json:"task_id"`
	}
	if err := c.do(ctx, http.MethodPost, "/v1/route_optimize", body, &out); err != nil {
		return "", err
	}
	if out.TaskID == "" {
		return "", fmt.Errorf("POST /v1/route_optimize: в ответе нет task_id")
	}
	return out.TaskID, nil
}

// Task — POST /v1/task_status.
func (c *Client) Task(ctx context.Context, taskID string) (maps.TaskState, error) {
	var out struct {
		Status string `json:"status"`
		Result *struct {
			Order []string `json:"order"`
			Legs  []struct {
				From      string `json:"from"`
				To        string `json:"to"`
				DistanceM int    `json:"distance_m"`
				DurationS int    `json:"duration_s"`
			} `json:"legs"`
			Total struct {
				DistanceM int `json:"distance_m"`
				DurationS int `json:"duration_s"`
			} `json:"total"`
			Attribution string `json:"attribution"`
		} `json:"result"`
		Error *Error `json:"error"`
	}
	err := c.do(ctx, http.MethodPost, "/v1/task_status", map[string]string{"task_id": taskID}, &out)
	var e *Error
	if errors.As(err, &e) && e.Code == "not_found" {
		return maps.TaskState{}, fmt.Errorf("%w: %s", maps.ErrTaskNotFound, e.Message)
	}
	if err != nil {
		return maps.TaskState{}, err
	}
	switch out.Status {
	case "working":
		return maps.TaskState{}, nil
	case "failed":
		if out.Error == nil {
			return maps.TaskState{}, fmt.Errorf("task_status: failed без error")
		}
		return maps.TaskState{Failed: &maps.Failure{Code: out.Error.Code, Message: out.Error.Message, Hint: out.Error.Hint, PointIDs: out.Error.PointIDs}}, nil
	case "completed":
		r := out.Result
		if r == nil || len(r.Legs) != len(r.Order)+1 {
			return maps.TaskState{}, fmt.Errorf("task_status: неполный result")
		}
		route := &maps.Route{Order: r.Order, DistanceM: r.Total.DistanceM, DurationS: r.Total.DurationS, Attribution: r.Attribution}
		for _, l := range r.Legs {
			route.Legs = append(route.Legs, maps.Leg{From: l.From, To: l.To, DistanceM: l.DistanceM, DurationS: l.DurationS})
		}
		return maps.TaskState{Route: route}, nil
	}
	return maps.TaskState{}, fmt.Errorf("task_status: неизвестный статус «%s»", out.Status)
}

// RouteLinks calls POST /v1/route_links: route links split into parts of max_points_per_link.
func (c *Client) RouteLinks(ctx context.Context, points []geo.Point) ([]maps.Link, error) {
	var out struct {
		Links []struct {
			URL       string `json:"url"`
			FromIndex int    `json:"from_index"`
			ToIndex   int    `json:"to_index"`
		} `json:"links"`
	}
	if err := c.do(ctx, http.MethodPost, "/v1/route_links", map[string]any{"points": points}, &out); err != nil {
		return nil, err
	}
	if len(out.Links) == 0 {
		return nil, fmt.Errorf("route_links: пустой ответ")
	}
	links := make([]maps.Link, len(out.Links))
	for i, l := range out.Links {
		links[i] = maps.Link{URL: l.URL, From: l.FromIndex, To: l.ToIndex}
	}
	return links, nil
}

// SearchLink calls POST /v1/maps_link with action "search": a link that searches Yandex Maps for the text.
func (c *Client) SearchLink(ctx context.Context, text string) (string, error) {
	var out struct {
		URL string `json:"url"`
	}
	if err := c.do(ctx, http.MethodPost, "/v1/maps_link", map[string]string{"action": "search", "text": text}, &out); err != nil {
		return "", err
	}
	if out.URL == "" {
		return "", fmt.Errorf("maps_link: в ответе нет url")
	}
	return out.URL, nil
}

// Geocode calls POST /v1/geocode with the largest limit, so that every exact match is seen.
// Exact is the Yandex geocoder precision "exact": the house is matched exactly.
func (c *Client) Geocode(ctx context.Context, address string) ([]maps.Place, error) {
	var out struct {
		Results *[]struct {
			Precision *string   `json:"precision"`
			Point     geo.Point `json:"point"`
		} `json:"results"`
	}
	if err := c.do(ctx, http.MethodPost, "/v1/geocode", map[string]any{"query": address, "limit": 10}, &out); err != nil {
		return nil, err
	}
	if out.Results == nil {
		return nil, fmt.Errorf("geocode: в ответе нет results")
	}
	places := make([]maps.Place, len(*out.Results))
	for i, r := range *out.Results {
		if r.Precision == nil {
			return nil, fmt.Errorf("geocode: нет precision — нужен геокодер Яндекса")
		}
		places[i] = maps.Place{Point: r.Point, Exact: *r.Precision == "exact"}
	}
	return places, nil
}

// Orgs calls POST /v1/suggest for organizations (types biz) with their uri.
func (c *Client) Orgs(ctx context.Context, text string) ([]maps.Org, error) {
	var out struct {
		Results *[]struct {
			Tags []string `json:"tags"`
			URI  *string  `json:"uri"`
		} `json:"results"`
	}
	if err := c.do(ctx, http.MethodPost, "/v1/suggest", map[string]any{"text": text, "types": []string{"biz"}, "limit": 10}, &out); err != nil {
		return nil, err
	}
	if out.Results == nil {
		return nil, fmt.Errorf("suggest: в ответе нет results")
	}
	orgs := make([]maps.Org, len(*out.Results))
	for i, r := range *out.Results {
		if r.URI == nil {
			return nil, fmt.Errorf("suggest: у подсказки нет uri — нужна версия all-maps с uri в подсказках")
		}
		orgs[i] = maps.Org{Tags: r.Tags, URI: *r.URI}
	}
	return orgs, nil
}

// Locate calls POST /v1/geocode with the uri of a suggestion: Yandex returns exactly that object.
func (c *Client) Locate(ctx context.Context, uri string) (geo.Point, error) {
	var out struct {
		Results []struct {
			Point geo.Point `json:"point"`
		} `json:"results"`
	}
	if err := c.do(ctx, http.MethodPost, "/v1/geocode", map[string]any{"uri": uri}, &out); err != nil {
		return geo.Point{}, err
	}
	if len(out.Results) != 1 {
		return geo.Point{}, fmt.Errorf("geocode: по uri %s объектов %d, ожидался один", uri, len(out.Results))
	}
	return out.Results[0].Point, nil
}
