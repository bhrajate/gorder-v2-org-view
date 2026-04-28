// Package stock is the domain layer of the stock bounded context.
// It has no dependency on databases, message queues, HTTP frameworks,
// or payment providers — those live under internal/stock/infrastructure.
package stock

// Item is the read model for a catalogue item, as seen by the stock
// bounded context. It replaces internal/stock/entity.Item.
type Item struct {
	ID       string
	Name     string
	Quantity int32
	PriceID  string
}

// ItemSpec is a lightweight request descriptor carrying an item id and
// the quantity to operate on.
type ItemSpec struct {
	ID       string
	Quantity int32
}
