package persistence

import "errors"

var (
	errNilOrder              = errors.New("nil order")
	errInsertedIDNotObjectID = errors.New("mongo returned InsertedID of unexpected type")
)
