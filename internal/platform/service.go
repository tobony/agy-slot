package platform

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
