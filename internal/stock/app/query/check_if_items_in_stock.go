package query

import (
	"context"
	"strings"

	"github.com/Nicknamezz00/gorder-v2/common/decorator"
	appports "github.com/Nicknamezz00/gorder-v2/stock/app/ports"
	"github.com/Nicknamezz00/gorder-v2/stock/domain/stock"
	"github.com/pkg/errors"
	"github.com/sirupsen/logrus"
)

const redisLockPrefix = "check_stock_"

type CheckIfItemsInStock struct {
	Items []*stock.ItemSpec
}

type CheckIfItemsInStockHandler decorator.QueryHandler[CheckIfItemsInStock, []*stock.Item]

type checkIfItemsInStockHandler struct {
	repo   stock.Repository
	prices appports.PriceLookup
	locker appports.Locker
}

func NewCheckIfItemsInStockHandler(
	repo stock.Repository,
	prices appports.PriceLookup,
	locker appports.Locker,
	logger *logrus.Entry,
	metricClient decorator.MetricsClient,
) CheckIfItemsInStockHandler {
	if repo == nil {
		panic("nil stock repository")
	}
	if prices == nil {
		panic("nil price lookup")
	}
	if locker == nil {
		panic("nil locker")
	}
	return decorator.ApplyQueryDecorators[CheckIfItemsInStock, []*stock.Item](
		checkIfItemsInStockHandler{repo: repo, prices: prices, locker: locker},
		logger,
		metricClient,
	)
}

func (h checkIfItemsInStockHandler) Handle(ctx context.Context, q CheckIfItemsInStock) ([]*stock.Item, error) {
	lockKey := lockKeyFor(q)
	if err := h.locker.Lock(ctx, lockKey); err != nil {
		return nil, errors.Wrapf(err, "acquire lock: key=%s", lockKey)
	}
	defer func() {
		if err := h.locker.Unlock(ctx, lockKey); err != nil {
			logrus.WithError(err).WithField("key", lockKey).Warn("release lock failed")
		}
	}()

	priced := make([]*stock.Item, 0, len(q.Items))
	for _, i := range q.Items {
		priceID, err := h.prices.GetPriceByProductID(ctx, i.ID)
		if err != nil {
			return nil, errors.Wrapf(err, "lookup price for %s", i.ID)
		}
		if priceID == "" {
			return nil, errors.Errorf("empty price id for %s", i.ID)
		}
		priced = append(priced, &stock.Item{
			ID:       i.ID,
			Quantity: i.Quantity,
			PriceID:  priceID,
		})
	}
	if err := h.reserve(ctx, q.Items); err != nil {
		return nil, err
	}
	return priced, nil
}

// reserve checks that every requested quantity is available and, if so,
// atomically deducts it via the repository's transactional UpdateStock.
// Missing ids are treated as quantity=0 — the caller will see them in
// ExceedStockError rather than NotFoundError since "unknown product" and
// "out of stock" are equivalent as far as ordering is concerned.
func (h checkIfItemsInStockHandler) reserve(ctx context.Context, requested []*stock.ItemSpec) error {
	ids := make([]string, 0, len(requested))
	for _, i := range requested {
		ids = append(ids, i.ID)
	}
	records, err := h.repo.GetStock(ctx, ids)
	if err != nil {
		return err
	}
	available := make(map[string]int32, len(records))
	for _, r := range records {
		available[r.ID] += r.Quantity
	}
	var shortfalls []stock.StockShortfall
	for _, item := range requested {
		if item.Quantity > available[item.ID] {
			shortfalls = append(shortfalls, stock.StockShortfall{
				ID:   item.ID,
				Want: item.Quantity,
				Have: available[item.ID],
			})
		}
	}
	if len(shortfalls) > 0 {
		return stock.ExceedStockError{FailedOn: shortfalls}
	}
	return h.repo.UpdateStock(ctx, requested, func(_ context.Context, existing []*stock.ItemSpec, req []*stock.ItemSpec) ([]*stock.ItemSpec, error) {
		out := make([]*stock.ItemSpec, 0, len(existing))
		for _, e := range existing {
			for _, r := range req {
				if e.ID == r.ID {
					out = append(out, &stock.ItemSpec{
						ID:       e.ID,
						Quantity: e.Quantity - r.Quantity,
					})
				}
			}
		}
		return out, nil
	})
}

func lockKeyFor(q CheckIfItemsInStock) string {
	ids := make([]string, 0, len(q.Items))
	for _, i := range q.Items {
		ids = append(ids, i.ID)
	}
	return redisLockPrefix + strings.Join(ids, "_")
}
