package platform

import "os"

// serviceEnvKeys are the non-secret settings a watch service must share with
// the interactive CLI to act on the same accounts.
var serviceEnvKeys = []string{"AGY_SLOT_BACKEND", "AGY_SLOT_DATA_DIR", "AGY_SLOT_HOME", "AGY_SLOT_AGY", "AGY_SLOT_APP", "AGY_SLOT_SCOPE"}

// ServiceEnv returns the AGY_SLOT_* variables currently set.
func ServiceEnv() map[string]string {
	env := map[string]string{}
	for _, k := range serviceEnvKeys {
		if v := os.Getenv(k); v != "" {
			env[k] = v
		}
	}
	return env
}

type ServiceStatus struct {
	Name   string
	Active bool
	Detail string
}

type ServiceManager interface {
	Kind() string
	Status() (ServiceStatus, error)
	On(exe string) error
	Off() error
	Restart() error
}
