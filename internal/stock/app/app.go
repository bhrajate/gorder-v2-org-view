package app

import "github.com/Nicknamezz00/gorder-v2/stock/app/query"

type Application struct {
	Queries Queries
}

type Queries struct {
	CheckIfItemsInStock query.CheckIfItemsInStockHandler
	GetItems            query.GetItemsHandler
}
