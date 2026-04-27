package order

// Item is a value object describing a catalogue item that has been priced
// and is ready to be included in an Order. It replaces the previous
// internal/order/entity.Item type.
type Item struct {
	ID       string
	Name     string
	Quantity int32
	PriceID  string
}

// ItemSpec is what a customer supplies when creating an order: an item id
// and how many units they want. It carries no catalogue data.
type ItemSpec struct {
	ID       string
	Quantity int32
}
