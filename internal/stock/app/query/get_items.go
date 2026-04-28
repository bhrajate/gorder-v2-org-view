package query

import (
	"context"

	"github.com/Nicknamezz00/gorder-v2/common/decorator"
	"github.com/Nicknamezz00/gorder-v2/stock/domain/stock"
	"github.com/sirupsen/logrus"
)

type GetItems struct {
	ItemIDs []string
}

type GetItemsHandler decorator.QueryHandler[GetItems, []*stock.Item]

type getItemsHandler struct {
	repo stock.Repository
}

func NewGetItemsHandler(
	repo stock.Repository,
	logger *logrus.Entry,
	metricClient decorator.MetricsClient,
) GetItemsHandler {
	if repo == nil {
		panic("nil stock repository")
	}
	return decorator.ApplyQueryDecorators[GetItems, []*stock.Item](
		getItemsHandler{repo: repo},
		logger,
		metricClient,
	)
}

func (h getItemsHandler) Handle(ctx context.Context, q GetItems) ([]*stock.Item, error) {
	return h.repo.GetItems(ctx, q.ItemIDs)
}
