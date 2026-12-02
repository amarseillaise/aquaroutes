// Package maps — порт «карты»: всё, что aquaroutes получает от all-maps (SPEC.md, раздел 6).
// Реализация выбирается в конфиге (ALLMAPS_TRANSPORT); в MVP — HTTP-адаптер internal/allmaps.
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
	From, To             string // id точки или "depot"
	DistanceM, DurationS int
}

// Route — точный оптимум объезда: порядок id без депо, все отрезки от депо и до депо.
type Route struct {
	Order                []string
	Legs                 []Leg
	DistanceM, DurationS int
	Attribution          string
}

// Failure — ошибка расчёта; PointIDs — точки, к которым она относится.
type Failure struct {
	Code, Message, Hint string
	PointIDs            []string
}

// TaskState — состояние задачи оптимизации: ни Route, ни Failed — ещё считается.
type TaskState struct {
	Route  *Route
	Failed *Failure
}

// Link — ссылка на часть маршрута; From и To — индексы точек включительно.
type Link struct {
	URL      string
	From, To int
}

// ErrTaskNotFound — all-maps не знает задачу (истекла или он перезапускался): отправить заново.
var ErrTaskNotFound = errors.New("all-maps: задача не найдена")

type Maps interface {
	StartOptimize(ctx context.Context, depot geo.Point, stops []Stop, truckT float64) (taskID string, err error)
	Task(ctx context.Context, taskID string) (TaskState, error)
	RouteLinks(ctx context.Context, points []geo.Point) ([]Link, error)
	SearchLink(ctx context.Context, text string) (string, error)
}
