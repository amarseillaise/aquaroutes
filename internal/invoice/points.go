package invoice

import (
	"fmt"
	"strings"
)

// Point is a delivery point: the trip rows sharing one address (SPEC.md, section 2).
type Point struct {
	Address        string
	Recipients     []Recipient // unique non-empty recipients in order of first appearance
	Phone, Comment string      // unique non-empty values of the point rows joined with "; "
}

// Recipient is one spelling of a point recipient and the rows that use it: 1C may write one
// station differently in different rows ("КОНЦЕПТ=ООО (Лукойл 50220 чт)" and "Лукойл 50220 чт (Кл - р)").
type Recipient struct {
	Name string
	Rows []Ref
}

// Ref is a table row: invoice number and № п/п (the numbering restarts in every invoice).
type Ref struct {
	Invoice string
	N       int
}

// Recipient returns the point recipients joined with "; ".
func (p Point) Recipient() string {
	names := make([]string, len(p.Recipients))
	for i, r := range p.Recipients {
		names[i] = r.Name
	}
	return strings.Join(names, "; ")
}

// Refs formats rows as "накладная 181492, № п/п 1, 2; накладная 181493, № п/п 4".
func Refs(rows []Ref) string {
	var b strings.Builder
	for i, r := range rows {
		if i > 0 && r.Invoice == rows[i-1].Invoice {
			fmt.Fprintf(&b, ", %d", r.N)
			continue
		}
		if i > 0 {
			b.WriteString("; ")
		}
		fmt.Fprintf(&b, "накладная %s, № п/п %d", r.Invoice, r.N)
	}
	return b.String()
}

// Points returns the trip's delivery points in order of first appearance; rows without an address are skipped.
func (d *Document) Points() []Point {
	var (
		out      []Point
		idx      = map[string]int{}
		phones   [][]string
		comments [][]string
	)
	for _, inv := range d.Invoices {
		for _, r := range inv.Rows {
			if r.Address == "" {
				continue
			}
			i, ok := idx[r.Address]
			if !ok {
				i = len(out)
				idx[r.Address] = i
				out = append(out, Point{Address: r.Address})
				phones, comments = append(phones, nil), append(comments, nil)
			}
			out[i].Recipients = addRecipient(out[i].Recipients, r.Recipient, Ref{inv.No, r.N})
			phones[i] = addUnique(phones[i], r.Phone)
			comments[i] = addUnique(comments[i], r.Comment)
		}
	}
	for i := range out {
		out[i].Phone = strings.Join(phones[i], "; ")
		out[i].Comment = strings.Join(comments[i], "; ")
	}
	return out
}

func addRecipient(list []Recipient, name string, row Ref) []Recipient {
	if name == "" {
		return list
	}
	for i := range list {
		if list[i].Name == name {
			list[i].Rows = append(list[i].Rows, row)
			return list
		}
	}
	return append(list, Recipient{name, []Ref{row}})
}

func addUnique(list []string, s string) []string {
	if s == "" {
		return list
	}
	for _, v := range list {
		if v == s {
			return list
		}
	}
	return append(list, s)
}
