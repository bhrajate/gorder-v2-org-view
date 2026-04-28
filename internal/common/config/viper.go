package config

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/spf13/viper"
)

// init is kept for the common case (local dev / tests) where the config
// lives at a known relative path from this source file. Production
// containers should set VIPER_CONFIG_PATH=/etc/gorder so we load the
// mounted yaml instead of relying on runtime.Caller, which would look
// for a /src path that doesn't exist in distroless images.
func init() {
	if err := NewViperConfig(); err != nil {
		panic(err)
	}
}

var once sync.Once

func NewViperConfig() (err error) {
	once.Do(func() {
		err = newViperConfig()
	})
	return
}

func newViperConfig() error {
	viper.SetConfigName("global")
	viper.SetConfigType("yaml")

	// In containers the source tree is gone; honour an explicit env var
	// first so operators can point us at a mounted ConfigMap without
	// recompiling. Falling back to the runtime.Caller lookup preserves
	// the original developer-loop behaviour.
	if envPath := os.Getenv("VIPER_CONFIG_PATH"); envPath != "" {
		viper.AddConfigPath(envPath)
	} else {
		relPath, err := getRelativePathFromCaller()
		if err != nil {
			return err
		}
		viper.AddConfigPath(relPath)
	}

	viper.EnvKeyReplacer(strings.NewReplacer(".", "_", "-", "_"))
	viper.AutomaticEnv()
	_ = viper.BindEnv("stripe-key", "STRIPE_KEY", "endpoint-stripe-secret", "ENDPOINT_STRIPE_SECRET")
	return viper.ReadInConfig()
}

func getRelativePathFromCaller() (relPath string, err error) {
	callerPwd, err := os.Getwd()
	if err != nil {
		return
	}
	_, here, _, _ := runtime.Caller(0)
	relPath, err = filepath.Rel(callerPwd, filepath.Dir(here))
	if err != nil {
		return
	}
	// Not printed via logrus because logging may not be set up yet at
	// config-load time; stderr keeps this off stdout so it doesn't
	// contaminate structured log parsers.
	fmt.Fprintf(os.Stderr, "viper config loaded from relpath=%s (caller=%s, pwd=%s)\n", relPath, here, callerPwd)
	return
}
