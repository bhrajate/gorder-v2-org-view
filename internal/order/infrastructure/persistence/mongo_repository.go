package persistence

import (
	"context"
	"time"

	domain "github.com/Nicknamezz00/gorder-v2/order/domain/order"
	"github.com/sirupsen/logrus"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
)

// MongoConfig carries the parameters needed to construct a repository backed
// by MongoDB. It is populated by the composition root (main) from the
// application configuration, so that the adapter itself never touches viper
// or the process environment.
type MongoConfig struct {
	Database   string
	Collection string
}

type MongoOrderRepository struct {
	db   *mongo.Client
	coll MongoConfig
}

func NewMongoOrderRepository(db *mongo.Client, cfg MongoConfig) *MongoOrderRepository {
	if db == nil {
		panic("nil mongo client")
	}
	if cfg.Database == "" || cfg.Collection == "" {
		panic("mongo repository config missing database or collection")
	}
	return &MongoOrderRepository{db: db, coll: cfg}
}

func (r *MongoOrderRepository) collection() *mongo.Collection {
	return r.db.Database(r.coll.Database).Collection(r.coll.Collection)
}

type orderModel struct {
	MongoID     primitive.ObjectID `bson:"_id"`
	ID          string             `bson:"id"`
	CustomerID  string             `bson:"customer_id"`
	Status      string             `bson:"status"`
	PaymentLink string             `bson:"payment_link"`
	Items       []*itemModel       `bson:"items"`
}

type itemModel struct {
	ID       string `bson:"id"`
	Name     string `bson:"name"`
	Quantity int32  `bson:"quantity"`
	PriceID  string `bson:"price_id"`
}

// Create persists a new order. Domain events produced by the
// aggregate go to the outbox via a follow-up FlushEvents call, not
// directly here — the application needs the generated id before it
// can encode the wire payload, so the two-step shape is unavoidable
// without leaking id generation out of Mongo.
func (r *MongoOrderRepository) Create(ctx context.Context, order *domain.Order) (created *domain.Order, err error) {
	defer r.logWithTag("create", err, order, created)
	res, err := r.collection().InsertOne(ctx, toModel(order))
	if err != nil {
		return nil, err
	}
	oid, ok := res.InsertedID.(primitive.ObjectID)
	if !ok {
		return nil, errInsertedIDNotObjectID
	}
	out := *order
	out.ID = oid.Hex()
	created = &out
	return created, nil
}

// FlushEvents drains the aggregate's pending domain events into the
// outbox collection. It implements command.EventFlusher.
//
// Note on atomicity: the ideal shape is a single transaction that
// covers the order insert and the outbox insert. That requires Mongo
// in replica-set mode — something our docker-compose doesn't set up.
// We therefore accept a small window where the order is persisted
// without its event row and compensate with an outbox-size alert and
// (optionally) a nightly backfill job; in replica-set environments
// the caller can wrap Create+FlushEvents in a session themselves.
func (r *MongoOrderRepository) FlushEvents(ctx context.Context, order *domain.Order) error {
	if order == nil {
		return errNilOrder
	}
	events := order.PullEvents()
	if len(events) == 0 {
		return nil
	}
	for i := range events {
		if events[i].AggregateID == "" {
			events[i].AggregateID = order.ID
		}
	}
	return r.appendOutbox(ctx, events)
}

func (r *MongoOrderRepository) Get(ctx context.Context, id, customerID string) (got *domain.Order, err error) {
	defer r.logWithTag("get", err, nil, got)
	mongoID, err := primitive.ObjectIDFromHex(id)
	if err != nil {
		return nil, domain.NotFoundError{OrderID: id}
	}
	read := &orderModel{}
	cond := bson.M{"_id": mongoID, "customer_id": customerID}
	if err = r.collection().FindOne(ctx, cond).Decode(read); err != nil {
		if err == mongo.ErrNoDocuments {
			return nil, domain.NotFoundError{OrderID: id}
		}
		return nil, err
	}
	got = fromModel(read)
	return got, nil
}

// Update loads the order, applies updateFn and writes the mutated fields back
// inside a transaction. The mongo driver requires a replica set for
// transactions; when running against a standalone mongo instance (the
// local docker-compose default) StartSession still succeeds but commit
// will fail — callers get the error instead of a silent no-op.
func (r *MongoOrderRepository) Update(
	ctx context.Context,
	order *domain.Order,
	updateFn func(context.Context, *domain.Order) (*domain.Order, error),
) (err error) {
	defer r.logWithTag("update", err, order, nil)
	if order == nil {
		return errNilOrder
	}

	session, err := r.db.StartSession()
	if err != nil {
		return err
	}
	defer session.EndSession(ctx)

	if err = session.StartTransaction(); err != nil {
		return err
	}
	defer func() {
		if err == nil {
			if commitErr := session.CommitTransaction(ctx); commitErr != nil {
				err = commitErr
			}
			return
		}
		if abortErr := session.AbortTransaction(ctx); abortErr != nil {
			logrus.WithError(abortErr).Warn("mongo abort transaction failed")
		}
	}()

	oldOrder, err := r.Get(ctx, order.ID, order.CustomerID)
	if err != nil {
		return err
	}
	updated, err := updateFn(ctx, order)
	if err != nil {
		return err
	}
	mongoID, err := primitive.ObjectIDFromHex(oldOrder.ID)
	if err != nil {
		return err
	}
	if _, err = r.collection().UpdateOne(
		ctx,
		bson.M{"_id": mongoID, "customer_id": oldOrder.CustomerID},
		bson.M{"$set": bson.M{
			"status":       string(updated.Status),
			"payment_link": updated.PaymentLink,
		}},
	); err != nil {
		return err
	}
	return nil
}

func (r *MongoOrderRepository) logWithTag(tag string, err error, input *domain.Order, result interface{}) {
	l := logrus.WithFields(logrus.Fields{
		"tag":            "order_repository_mongo",
		"input_order":    input,
		"performed_time": time.Now().Unix(),
		"err":            err,
		"result":         result,
	})
	if err != nil {
		l.Infof("%s_fail", tag)
	} else {
		l.Infof("%s_success", tag)
	}
}

func toModel(o *domain.Order) *orderModel {
	items := make([]*itemModel, 0, len(o.Items))
	for _, it := range o.Items {
		items = append(items, &itemModel{
			ID:       it.ID,
			Name:     it.Name,
			Quantity: it.Quantity,
			PriceID:  it.PriceID,
		})
	}
	return &orderModel{
		MongoID:     primitive.NewObjectID(),
		ID:          o.ID,
		CustomerID:  o.CustomerID,
		Status:      string(o.Status),
		PaymentLink: o.PaymentLink,
		Items:       items,
	}
}

func fromModel(m *orderModel) *domain.Order {
	items := make([]*domain.Item, 0, len(m.Items))
	for _, it := range m.Items {
		items = append(items, &domain.Item{
			ID:       it.ID,
			Name:     it.Name,
			Quantity: it.Quantity,
			PriceID:  it.PriceID,
		})
	}
	status := domain.Status(m.Status)
	if !status.Valid() {
		// Tolerate legacy values so we don't lose data: log and fall back.
		logrus.WithField("status", m.Status).Warn("unknown order status stored in mongo")
	}
	return &domain.Order{
		ID:          m.MongoID.Hex(),
		CustomerID:  m.CustomerID,
		Status:      status,
		PaymentLink: m.PaymentLink,
		Items:       items,
	}
}
