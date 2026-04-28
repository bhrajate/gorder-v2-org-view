package stock

import (
	"errors"
	"fmt"
	"strings"
)

// ErrNotImplemented is returned by adapters that have not yet been
// wired for a given operation. It is strictly better than panicking:
// callers can still make a deliberate decision (retry, fall back,
// return to the client) instead of crashing the process.
var ErrNotImplemented = errors.New("stock: operation not implemented")

// NotFoundError is returned when a repository lookup cannot resolve
// every requested item id.
type NotFoundError struct {
	Missing []string
}

func (e NotFoundError) Error() string {
	return fmt.Sprintf("these items not found in stock: %s", strings.Join(e.Missing, ","))
}

// StockShortfall captures one line of an ExceedStockError report.
type StockShortfall struct {
	ID   string
	Want int32
	Have int32
}

// ExceedStockError is returned when the caller requested more units of
// one or more items than are available.
type ExceedStockError struct {
	FailedOn []StockShortfall
}

func (e ExceedStockError) Error() string {
	parts := make([]string, 0, len(e.FailedOn))
	for _, v := range e.FailedOn {
		parts = append(parts, fmt.Sprintf("product_id=%s, want %d, have %d", v.ID, v.Want, v.Have))
	}
	return fmt.Sprintf("not enough stock for [%s]", strings.Join(parts, ","))
}
