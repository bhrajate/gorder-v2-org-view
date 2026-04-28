package persistence_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	_ "github.com/Nicknamezz00/gorder-v2/common/config"
	"github.com/Nicknamezz00/gorder-v2/stock/domain/stock"
	"github.com/Nicknamezz00/gorder-v2/stock/infrastructure/persistence"
	"github.com/Nicknamezz00/gorder-v2/stock/infrastructure/persistent"
	"github.com/Nicknamezz00/gorder-v2/stock/infrastructure/persistent/builder"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// setupTestDB is an integration fixture: it requires a reachable MySQL
// server pointed at by the standard config. The tests skip if that fails
// so they do not spuriously break hermetic CI environments — but will
// exercise the pessimistic-lock code path when run locally against docker.
func setupTestDB(t *testing.T) *persistent.MySQL {
	t.Helper()
	dsn := fmt.Sprintf(
		"%s:%s@tcp(%s:%s)/%s?charset=utf8mb4&parseTime=True&loc=Local",
		viper.GetString("mysql.user"),
		viper.GetString("mysql.password"),
		viper.GetString("mysql.host"),
		viper.GetString("mysql.port"),
		"",
	)
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Skipf("mysql unreachable, skipping: %v", err)
	}

	testDB := viper.GetString("mysql.dbname") + "_shadow"
	assert.NoError(t, db.Exec("DROP DATABASE IF EXISTS "+testDB).Error)
	assert.NoError(t, db.Exec("CREATE DATABASE IF NOT EXISTS "+testDB).Error)

	dsn = fmt.Sprintf(
		"%s:%s@tcp(%s:%s)/%s?charset=utf8mb4&parseTime=True&loc=Local",
		viper.GetString("mysql.user"),
		viper.GetString("mysql.password"),
		viper.GetString("mysql.host"),
		viper.GetString("mysql.port"),
		testDB,
	)
	db, err = gorm.Open(mysql.Open(dsn), &gorm.Config{
		Logger: gormlogger.Default.LogMode(gormlogger.Info),
	})
	assert.NoError(t, err)
	assert.NoError(t, db.AutoMigrate(&persistent.StockModel{}))
	return persistent.NewMySQLWithDB(db)
}

func TestMySQLRepository_UpdateStock_Race(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := setupTestDB(t)

	const (
		testItem            = "item-1"
		initialStock  int32 = 100
		concurrency         = 10
	)
	assert.NoError(t, db.Create(ctx, nil, &persistent.StockModel{
		ProductID: testItem,
		Quantity:  initialStock,
	}))

	repo := persistence.NewMySQLRepository(db)
	var wg sync.WaitGroup
	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := repo.UpdateStock(ctx, []*stock.ItemSpec{{ID: testItem, Quantity: 1}},
				decrementFn)
			assert.NoError(t, err)
		}()
	}
	wg.Wait()

	res, err := db.BatchGetStockByID(ctx, builder.NewStock().ProductIDs(testItem))
	assert.NoError(t, err)
	assert.NotEmpty(t, res)
	assert.Equal(t, initialStock-int32(concurrency), res[0].Quantity)
}

func TestMySQLRepository_UpdateStock_OverSell(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := setupTestDB(t)

	const (
		testItem            = "item-1"
		initialStock  int32 = 5
		concurrency         = 100
	)
	assert.NoError(t, db.Create(ctx, nil, &persistent.StockModel{
		ProductID: testItem,
		Quantity:  initialStock,
	}))

	repo := persistence.NewMySQLRepository(db)
	var wg sync.WaitGroup
	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// We intentionally ignore the error: once the stock hits 0
			// subsequent attempts fail at the QuantityGT guard, which is
			// the correct behaviour. The invariant we care about is
			// that the final on-hand value is never negative.
			_ = repo.UpdateStock(ctx, []*stock.ItemSpec{{ID: testItem, Quantity: 1}}, decrementFn)
		}()
		time.Sleep(20 * time.Millisecond)
	}
	wg.Wait()

	res, err := db.BatchGetStockByID(ctx, builder.NewStock().ProductIDs(testItem))
	assert.NoError(t, err)
	assert.NotEmpty(t, res)
	assert.GreaterOrEqual(t, res[0].Quantity, int32(0))
}

func decrementFn(_ context.Context, existing, requested []*stock.ItemSpec) ([]*stock.ItemSpec, error) {
	out := make([]*stock.ItemSpec, 0, len(existing))
	for _, e := range existing {
		for _, r := range requested {
			if e.ID == r.ID {
				out = append(out, &stock.ItemSpec{
					ID:       e.ID,
					Quantity: e.Quantity - r.Quantity,
				})
			}
		}
	}
	return out, nil
}
