// Package maps is the maps port: everything aquaroutes gets from all-maps (SPEC.md, section 6).
// The implementation is chosen in the config (ALLMAPS_TRANSPORT); the MVP has the HTTP adapter internal/allmaps.
package maps

import (
	"context"
	"errors"

	"aquaroutes/internal/geo"
)

type Stop struct {
	ID string
	geo.Point
}

type Leg struct {
	From, To             string // point id or "depot"
	DistanceM, DurationS int
}

// Route is the exact optimal tour: the order of ids without the depot, all legs from and back to the depot.
type Route struct {
	Order                []string
	Legs                 []Leg
	DistanceM, DurationS int
	Attribution          string
}

// Failure is a calculation error; PointIDs are the points it refers to.
type Failure struct {
	Code, Message, Hint string
	PointIDs            []string
}

// TaskState is the optimization task state: neither Route nor Failed means still running.
type TaskState struct {
	Route  *Route
	Failed *Failure
}

// Link is a link to a part of the route; From and To are inclusive point indexes.
type Link struct {
	URL      string
	From, To int
}

// Place is a geocoder result; Exact means the house was matched exactly.
type Place struct {
	geo.Point
	Exact bool
}

// Org is an organization Yandex suggests for a search text; Locate turns its URI into coordinates.
type Org struct {
	Tags []string // object kind and activity: "business", "gasstation"
	URI  string
}

// ErrTaskNotFound: all-maps does not know the task (expired or restarted), so send it again.
var ErrTaskNotFound = errors.New("all-maps: задача не найдена")

type Maps interface {
	StartOptimize(ctx context.Context, depot geo.Point, stops []Stop, truckT float64) (taskID string, err error)
	Task(ctx context.Context, taskID string) (TaskState, error)
	RouteLinks(ctx context.Context, points []geo.Point) ([]Link, error)
	SearchLink(ctx context.Context, text string) (string, error)
	Geocode(ctx context.Context, address string) ([]Place, error)
	// Orgs suggests organizations for a free text, as the Yandex Maps search box does.
	Orgs(ctx context.Context, text string) ([]Org, error)
	// Locate returns the point of an organization by its URI from Orgs.
	Locate(ctx context.Context, uri string) (geo.Point, error)
}
