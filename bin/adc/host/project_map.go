package host

import (
	"fmt"
	"io"
)

// RefreshProjectMap never starts or replaces a container. Its registry write
// has already completed before entering the runtime's own delivery lock.
func (a *App) RefreshProjectMap(out io.Writer) error {
	if err := a.shared().RequireHost(); err != nil {
		return err
	}
	return a.shared().LockedFile("lifecycle.lockfile", func() error {
		return a.refreshProjectMap(realDocker(), func() error {
			return a.Exec("", []string{"adc", "workspace", "map"}, false)
		}, out)
	})
}

func (a *App) refreshProjectMap(d dockerCommands, apply func() error, out io.Writer) error {
	c, err := a.shared().Load()
	if err != nil {
		return err
	}
	container, err := d.container(a.shared().Container(c))
	if err != nil {
		return err
	}
	if container == nil || container.State.Status != "running" {
		fmt.Fprintln(out, "Карта обновится при запуске workspace; откройте новую сессию агента после запуска.")
		return nil
	}
	if err := apply(); err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, "Откройте новую сессию агента, чтобы применить связанный набор каталогов.")
	return err
}
