// Package pagination is the single list contract: ?page=1&per_page=20 -> {items, meta}.
package pagination

import (
	"net/http"
	"strconv"
)

const (
	DefaultPerPage = 20
	MaxPerPage     = 100
)

type Params struct {
	Page    int
	PerPage int
}

func (p Params) Limit() int32  { return int32(p.PerPage) }
func (p Params) Offset() int32 { return int32((p.Page - 1) * p.PerPage) }

// Parse reads page/per_page, clamping to sane bounds (hard max 100).
func Parse(r *http.Request) Params {
	p := Params{Page: 1, PerPage: DefaultPerPage}
	if v, err := strconv.Atoi(r.URL.Query().Get("page")); err == nil && v > 0 {
		p.Page = v
	}
	if v, err := strconv.Atoi(r.URL.Query().Get("per_page")); err == nil && v > 0 {
		p.PerPage = v
	}
	if p.PerPage > MaxPerPage {
		p.PerPage = MaxPerPage
	}
	if p.Page > 100000 {
		p.Page = 100000
	}
	return p
}

type Meta struct {
	Page    int   `json:"page"`
	PerPage int   `json:"per_page"`
	Total   int64 `json:"total"`
}

type Response[T any] struct {
	Items []T  `json:"items"`
	Meta  Meta `json:"meta"`
}

func NewResponse[T any](items []T, p Params, total int64) Response[T] {
	if items == nil {
		items = []T{}
	}
	return Response[T]{Items: items, Meta: Meta{Page: p.Page, PerPage: p.PerPage, Total: total}}
}
