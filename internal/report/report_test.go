package report

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/ledongthuc/pdf"
)

func sample(n int) Route {
	r := Route{
		Invoices: []Invoice{{"179990", "04.11.2026"}, {"180009", "04.11.2026"}},
		Driver:   "Иванов И. И.",
		ReturnM:  95448, ReturnS: 4564,
		DistanceM: 685312, DurationS: 39789,
		Attribution: "© участники OpenStreetMap",
		Skipped:     []Stop{{Name: "Север Снаб=ООО( №33)ПРЕДОПЛАТА)", Recipient: "Север Снаб=ООО( №33)ПРЕДОПЛАТА)", Address: "142850, Московская обл, Ступинский р-н, Малино п"}},
	}
	for i := 1; i <= n; i++ {
		r.Stops = append(r.Stops, Stop{N: i, Name: fmt.Sprintf("Лукойл №6947%d", i), Recipient: fmt.Sprintf("Лукойл 6947%d пн, чт Кл", i),
			Address:   "170518, Тверская обл, Калининский р-н, Никулинское с/п, Кривцово д, а/д М-10 Москва-С.-Петербург 171 км справа (окружная дорога вокруг Твери) ()",
			Phone:     "Екатерина 89301735615 менеджер АЗС, график приёмки товара с 08:00 до 18:00",
			DistanceM: 2000 * i, DurationS: 300 * i})
	}
	r.Links = []Link{{URL: "https://yandex.ru/maps/?rtext=55.477931,37.729563~56.2,36.8&rtt=auto", From: 0, To: 19},
		{URL: "https://yandex.ru/maps/?rtext=56.7,36.0~55.477931,37.729563&rtt=auto", From: 19, To: n + 1}}
	return r
}

func TestPDF(t *testing.T) {
	r := sample(30)
	data, err := PDF(r)
	if err != nil {
		t.Fatal(err)
	}
	if p := os.Getenv("REPORT_PDF"); p != "" { // for a visual check
		os.WriteFile(p, data, 0o644)
	}
	rd, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	if rd.NumPage() < 2 {
		t.Errorf("страниц %d: 30 точек с переносами не помещаются на одну", rd.NumPage())
	}
	var text strings.Builder
	for i := 1; i <= rd.NumPage(); i++ {
		s, err := rd.Page(i).GetPlainText(nil)
		if err != nil {
			t.Fatal(err)
		}
		text.WriteString(s)
	}
	got := strings.ReplaceAll(text.String(), "\n", "")
	for _, want := range []string{"Маршрут — Накладные № 179990, 180009 от 04.11.2026", "Водитель: Иванов И. И.",
		"Лукойл 69471 пн, чт Кл", "Возврат в депо", "Итого: 685 км, 11 ч 03 мин в пути.",
		"Часть 1: депо → точка 19", "Часть 2: точка 19 → депо", "Вне маршрута", "Север Снаб", "© участники OpenStreetMap"} {
		if !strings.Contains(got, want) {
			t.Errorf("в PDF нет %q", want)
		}
	}
}

func TestTexts(t *testing.T) {
	r := sample(3)
	loading := Loading(r)
	wantLoading := "На среду 04.11.2026. Накладные №179990, №180009\n\n" +
		"1. Лукойл №69473\n2. Лукойл №69472\n3. Лукойл №69471\n\n" +
		"Грузить с последнего\n\n" +
		"Вне маршрута, грузить в самую последнюю очередь:\n\n• Север Снаб=ООО( №33)ПРЕДОПЛАТА)"
	if loading != wantLoading {
		t.Errorf("погрузка:\n%s\nожидалось:\n%s", loading, wantLoading)
	}
	// Invoices of different days: each day with its weekday.
	r2 := Route{Invoices: []Invoice{{"1", "09.11.2026"}, {"2", "10.11.2026"}}, Stops: r.Stops[:1]}
	if got := Loading(r2); got != "На понедельник 09.11.2026, вторник 10.11.2026. Накладные №1, №2\n\n1. Лукойл №69471\n\nГрузить с последнего" {
		t.Errorf("разные дни:\n%s", got)
	}
	links := Links(r)
	for _, want := range []string{"2 части", "1) депо → точка 19", "2) точка 19 → депо", r.Links[1].URL, "Совет: в Яндекс.Картах можно включить грузовой режим."} {
		if !strings.Contains(links, want) {
			t.Errorf("в ссылках нет %q:\n%s", want, links)
		}
	}
	r.Links = r.Links[:1]
	if got := Links(r); !strings.HasPrefix(got, "Маршрут в Яндекс.Картах:\nhttps://") {
		t.Errorf("одна ссылка:\n%s", got)
	}
	if got := r.Summary(); got != "Накладные № 179990, 180009 от 04.11.2026: 3 точки, 685 км, 11 ч 03 мин; вне маршрута — 1" {
		t.Errorf("сводка %q", got)
	}
}

func TestFormat(t *testing.T) {
	for in, want := range map[int]string{59: "1 мин", 3599: "1 ч 00 мин", 39789: "11 ч 03 мин", 1500: "25 мин"} {
		if got := Duration(in); got != want {
			t.Errorf("Duration(%d) = %q, ожидалось %q", in, got, want)
		}
	}
	for in, want := range map[int]string{95194: "95,2 км", 685312: "685 км", 647: "0,6 км"} {
		if got := Km(in); got != want {
			t.Errorf("Km(%d) = %q, ожидалось %q", in, got, want)
		}
	}
	for n, want := range map[int]string{1: "1 точка", 3: "3 точки", 11: "11 точек", 21: "21 точка", 25: "25 точек", 28: "28 точек"} {
		if got := points(n); got != want {
			t.Errorf("points(%d) = %q", n, got)
		}
	}
}
