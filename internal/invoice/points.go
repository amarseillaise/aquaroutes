package invoice

import (
	"fmt"
	"strings"
)

// Point is a delivery point: the trip rows sharing one address (SPEC.md, section 2).
type Point struct {
	Recipient, Address string
	Phone, Comment     string // unique non-empty values of the point rows joined with "; "
}

// Points returns the trip's delivery points in order of first appearance; rows without an address are skipped.
func (d *Document) Points() ([]Point, error) {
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
				out = append(out, Point{Recipient: r.Recipient, Address: r.Address})
				phones, comments = append(phones, nil), append(comments, nil)
			}
			if out[i].Recipient != r.Recipient {
				return nil, fmt.Errorf("у адреса %q разные получатели: %q и %q", r.Address, out[i].Recipient, r.Recipient)
			}
			phones[i] = addUnique(phones[i], r.Phone)
			comments[i] = addUnique(comments[i], r.Comment)
		}
	}
	for i := range out {
		out[i].Phone = strings.Join(phones[i], "; ")
		out[i].Comment = strings.Join(comments[i], "; ")
	}
	return out, nil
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
