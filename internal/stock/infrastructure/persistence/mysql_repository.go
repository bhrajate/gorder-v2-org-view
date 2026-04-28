// Package persistence implements the stock Repository on top of MySQL.
// It owns the mapping between domain types and the gorm model, and
// owns the concurrency strategy (pessimistic SELECT ... FOR UPDATE).
package persistence

import (
	"context"

	"github.com/Nicknamezz00/gorder-v2/stock/domain/stock"
	"github.com/Nicknamezz00/gorder-v2/stock/infrastructure/persistent"
	"github.com/Nicknamezz00/gorder-v2/stock/infrastructure/persistent/builder"
	"github.com/pkg/errors"
	"github.com/sirupsen/logrus"
	"gorm.io/gorm"
)

type MySQLRepository struct {
	db *persistent.MySQL
}

func NewMySQLRepository(db *persistent.MySQL) *MySQLRepository {
	if db == nil {
		panic("nil mysql handle")
	}
	return &MySQLRepository{db: db}
}

var _ stock.Repository = (*MySQLRepository)(nil)

// GetItems is currently unimplemented — the schema does not yet store
// the catalogue columns (name, price id). Returning ErrNotImplemented
// lets callers decide their own fallback instead of crashing.
func (m *MySQLRepository) GetItems(_ context.Context, _ []string) ([]*stock.Item, error) {
	return nil, stock.ErrNotImplemented
}

func (m *MySQLRepository) GetStock(ctx context.Context, ids []string) ([]*stock.ItemSpec, error) {
	data, err := m.db.BatchGetStockByID(ctx, builder.NewStock().ProductIDs(ids...))
	if err != nil {
		return nil, errors.Wrap(err, "BatchGetStockByID")
	}
	out := make([]*stock.ItemSpec, 0, len(data))
	for _, d := range data {
		out = append(out, &stock.ItemSpec{
			ID:       d.ProductID,
			Quantity: d.Quantity,
		})
	}
	return out, nil
}

func (m *MySQLRepository) UpdateStock(
	ctx context.Context,
	data []*stock.ItemSpec,
	updateFn func(ctx context.Context, existing []*stock.ItemSpec, requested []*stock.ItemSpec) ([]*stock.ItemSpec, error),
) error {
	return m.db.StartTransaction(func(tx *gorm.DB) (err error) {
		defer func() {
			if err != nil {
				logrus.WithError(err).Warn("update stock transaction failed")
			}
		}()
		return m.updatePessimistic(ctx, tx, data, updateFn)
	})
}

func (m *MySQLRepository) updatePessimistic(
	ctx context.Context,
	tx *gorm.DB,
	data []*stock.ItemSpec,
	updateFn func(ctx context.Context, existing []*stock.ItemSpec, requested []*stock.ItemSpec) ([]*stock.ItemSpec, error),
) error {
	dest, err := m.db.BatchGetStockByID(ctx, builder.NewStock().ProductIDs(idsOf(data)...).ForUpdate())
	if err != nil {
		return errors.Wrap(err, "failed to find data")
	}
	existing := fromModels(dest)
	updated, err := updateFn(ctx, existing, data)
	if err != nil {
		return err
	}
	for _, upd := range updated {
		for _, req := range data {
			if upd.ID != req.ID {
				continue
			}
			if err := m.db.Update(
				ctx,
				tx,
				builder.NewStock().ProductIDs(upd.ID).QuantityGT(req.Quantity),
				map[string]any{"quantity": gorm.Expr("quantity - ?", req.Quantity)},
			); err != nil {
				return errors.Wrapf(err, "update stock for %s", upd.ID)
			}
		}
	}
	return nil
}

func fromModels(rows []persistent.StockModel) []*stock.ItemSpec {
	out := make([]*stock.ItemSpec, 0, len(rows))
	for _, r := range rows {
		out = append(out, &stock.ItemSpec{
			ID:       r.ProductID,
			Quantity: r.Quantity,
		})
	}
	return out
}

func idsOf(items []*stock.ItemSpec) []string {
	ids := make([]string, 0, len(items))
	for _, i := range items {
		ids = append(ids, i.ID)
	}
	return ids
}
