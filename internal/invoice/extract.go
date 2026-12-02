package invoice

import (
	"fmt"

	"github.com/ledongthuc/pdf"
)

// Rect — прямоугольник в координатах страницы (pt, Y вверх).
type Rect struct{ X0, Y0, X1, Y1 float64 }

// Run — один текстовый прогон (Tj/TJ): начало базовой линии и строка.
type Run struct {
	X, Y float64
	S    string
}

// Cell — клип-область `q … re W n … Q` и текст, нарисованный внутри неё.
// Печатная форма 1С (libHaru) так рисует каждую ячейку, включая пустые.
type Cell struct {
	Clip Rect
	Runs []Run
}

// known — операторы формы 1С. Любой другой означает, что документ не тот.
var known = map[string]bool{
	"CS": true, "cs": true, "SCN": true, "scn": true, "w": true,
	"q": true, "Q": true, "re": true, "W": true, "n": true, "B": true,
	"m": true, "l": true, "S": true,
	"BT": true, "ET": true, "Tf": true, "Td": true, "TJ": true, "Tj": true,
}

// extractPage — ячейки страницы в порядке отрисовки. Текст привязан к самой
// внутренней клип-области на момент вывода, а не к координатам.
// Позиции глифов из pdf.Page.Content не используются: для шрифтов Identity-H они неточны.
func extractPage(p pdf.Page) (cells []Cell, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("%v", r)
		}
	}()
	var (
		path     []Rect
		clipNext bool
		clips    = []int{-1} // по уровням q: индекс самой внутренней клип-области или -1
		enc      pdf.TextEncoding
		tx, ty   float64
		inText   bool
	)
	pdf.Interpret(p.V.Key("Contents"), func(stk *pdf.Stack, op string) {
		if !known[op] {
			panic(fmt.Sprintf("неожиданный оператор PDF %q", op))
		}
		args := make([]pdf.Value, stk.Len())
		for i := len(args) - 1; i >= 0; i-- {
			args[i] = stk.Pop()
		}
		switch op {
		case "q":
			clips = append(clips, clips[len(clips)-1])
		case "Q":
			if len(clips) == 1 {
				panic("Q без q")
			}
			clips = clips[:len(clips)-1]
		case "re":
			x, y, w, h := args[0].Float64(), args[1].Float64(), args[2].Float64(), args[3].Float64()
			path = append(path, Rect{x, y, x + w, y + h})
		case "W":
			clipNext = true
		case "n":
			if clipNext {
				if len(path) != 1 {
					panic("клип-область не из одного прямоугольника")
				}
				cells = append(cells, Cell{Clip: path[0]})
				clips[len(clips)-1] = len(cells) - 1
			}
			path, clipNext = nil, false
		case "B", "S":
			path = nil
		case "BT":
			inText, tx, ty = true, 0, 0
		case "ET":
			inText = false
		case "Tf":
			font := p.Font(args[0].Name())
			if enc = font.Encoder(); enc == nil {
				panic("у шрифта нет кодировки: " + args[0].Name())
			}
		case "Td":
			tx += args[0].Float64()
			ty += args[1].Float64()
		case "Tj", "TJ":
			cur := clips[len(clips)-1]
			switch {
			case !inText:
				panic(op + " вне BT/ET")
			case enc == nil:
				panic(op + " до выбора шрифта")
			case cur < 0:
				panic("текст вне клип-области")
			}
			var s string
			if op == "Tj" {
				s = enc.Decode(args[0].RawString())
			} else {
				for i := 0; i < args[0].Len(); i++ {
					if v := args[0].Index(i); v.Kind() == pdf.String {
						s += enc.Decode(v.RawString())
					}
				}
			}
			cells[cur].Runs = append(cells[cur].Runs, Run{tx, ty, s})
		}
	})
	return cells, nil
}
