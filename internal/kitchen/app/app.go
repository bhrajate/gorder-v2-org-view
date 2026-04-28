package app

import "github.com/Nicknamezz00/gorder-v2/kitchen/app/command"

// Application bundles the kitchen bounded context's use-case handlers.
// Today there is only a single handler (CookOrder) but we keep the same
// shape as other services so wiring patterns stay uniform.
type Application struct {
	CookOrder *command.Handler
}
