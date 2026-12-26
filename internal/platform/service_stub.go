//go:build !linux && !darwin

package platform

import "errors"

type StubService struct{}

func NewServiceManager() ServiceManager { return &StubService{} }
func (s *StubService) Kind() string     { return "unsupported" }

func (s *StubService) Status() (ServiceStatus, error) {
	return ServiceStatus{Name: "unsupported", Detail: "no service manager adapter"}, nil
}
func (s *StubService) On(exe string) error {
	return errors.New("service manager is not supported on this platform")
}
func (s *StubService) Off() error {
	return errors.New("service manager is not supported on this platform")
}
func (s *StubService) Restart() error {
	return errors.New("service manager is not supported on this platform")
}
