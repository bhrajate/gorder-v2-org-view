package ports

import (
	"fmt"
	"net/url"

	"github.com/Nicknamezz00/gorder-v2/common"
	client "github.com/Nicknamezz00/gorder-v2/common/client/order"
	"github.com/Nicknamezz00/gorder-v2/common/consts"
	"github.com/Nicknamezz00/gorder-v2/common/handler/errors"
	"github.com/Nicknamezz00/gorder-v2/order/app"
	"github.com/Nicknamezz00/gorder-v2/order/app/command"
	"github.com/Nicknamezz00/gorder-v2/order/app/dto"
	"github.com/Nicknamezz00/gorder-v2/order/app/query"
	domain "github.com/Nicknamezz00/gorder-v2/order/domain/order"
	"github.com/gin-gonic/gin"
)

// HTTPServer implements the generated ServerInterface.
// It is intentionally a thin wrapper: parse request → call application →
// translate result / error. No business rules here.
type HTTPServer struct {
	common.BaseResponse
	app         app.Application
	successURL  string // template; may contain {customer_id} / {order_id}
}

// NewHTTPServer wires the HTTP port. successURLTemplate is a fmt string
// with exactly two %s placeholders (customerID, orderID), supplied by the
// composition root so that host/port/scheme never leak into the handler.
func NewHTTPServer(app app.Application, successURLTemplate string) *HTTPServer {
	if successURLTemplate == "" {
		successURLTemplate = "/success?customerID=%s&orderID=%s"
	}
	return &HTTPServer{app: app, successURL: successURLTemplate}
}

func (h *HTTPServer) PostCustomerCustomerIdOrders(c *gin.Context, customerID string) {
	var (
		req  client.CreateOrderRequest
		resp dto.CreateOrderResponse
		err  error
	)
	defer func() {
		h.Response(c, err, &resp)
	}()

	if err = c.ShouldBindJSON(&req); err != nil {
		err = errors.NewWithError(consts.ErrnoBindRequestError, err)
		return
	}
	if err = h.validate(req); err != nil {
		err = errors.NewWithError(consts.ErrnoRequestValidateError, err)
		return
	}
	r, err := h.app.Commands.CreateOrder.Handle(c.Request.Context(), command.CreateOrder{
		CustomerID: req.CustomerId,
		Items:      clientItemsToSpecs(req.Items),
	})
	if err != nil {
		return
	}
	resp = dto.CreateOrderResponse{
		OrderID:     r.OrderID,
		CustomerID:  req.CustomerId,
		RedirectURL: h.buildRedirectURL(req.CustomerId, r.OrderID),
	}
}

func (h *HTTPServer) GetCustomerCustomerIdOrdersOrderId(c *gin.Context, customerID string, orderID string) {
	var (
		err  error
		resp interface{}
	)
	defer func() {
		h.Response(c, err, resp)
	}()

	o, err := h.app.Queries.GetCustomerOrder.Handle(c.Request.Context(), query.GetCustomerOrder{
		OrderID:    orderID,
		CustomerID: customerID,
	})
	if err != nil {
		return
	}

	resp = orderToClient(o)
}

func (h *HTTPServer) validate(req client.CreateOrderRequest) error {
	if len(req.Items) == 0 {
		return fmt.Errorf("items cannot be empty")
	}
	for _, v := range req.Items {
		if v.Quantity <= 0 {
			return fmt.Errorf("quantity must be positive, got %d from %s", v.Quantity, v.Id)
		}
	}
	return nil
}

func (h *HTTPServer) buildRedirectURL(customerID, orderID string) string {
	// We only format values into a trusted template; escape them to avoid
	// producing a malformed URL when ids contain reserved characters.
	return fmt.Sprintf(h.successURL, url.QueryEscape(customerID), url.QueryEscape(orderID))
}

func clientItemsToSpecs(items []client.ItemWithQuantity) []*domain.ItemSpec {
	out := make([]*domain.ItemSpec, 0, len(items))
	for _, i := range items {
		out = append(out, &domain.ItemSpec{
			ID:       i.Id,
			Quantity: i.Quantity,
		})
	}
	return out
}

func orderToClient(o *domain.Order) *client.Order {
	if o == nil {
		return nil
	}
	items := make([]client.Item, 0, len(o.Items))
	for _, it := range o.Items {
		items = append(items, client.Item{
			Id:       it.ID,
			Name:     it.Name,
			Quantity: it.Quantity,
			PriceId:  it.PriceID,
		})
	}
	return &client.Order{
		Id:          o.ID,
		CustomerId:  o.CustomerID,
		Status:      o.Status.String(),
		PaymentLink: o.PaymentLink,
		Items:       items,
	}
}
