package runtime

import (
	"errors"
	shared "github.com/foxford/ai-devcontainer/bin/adc/internal"
	"os"
	"path/filepath"
	"strings"
)

func (a *App) Agent(args []string) error {
	if len(args) == 0 {
		return errors.New("adc agent <" + strings.Join(agentNames(), "|") + "> [arguments...]")
	}
	name, argv := args[0], args[1:]
	if len(argv) > 0 && argv[0] == "--" {
		argv = argv[1:]
	}
	driver := findAgentDriver(name)
	if driver == nil {
		return errors.New("неподдерживаемый agent adapter")
	}
	real := filepath.Join(toolsHome(), "bin", name)
	if _, err := os.Stat(real); err != nil {
		return err
	}
	administrative := os.Getenv("ADC_DELIVERY") == "1" || driver.Administrative(argv)
	if !administrative {
		dir, _ := os.Getwd()
		root, err := shared.Output(dir, "git", "rev-parse", "--show-toplevel")
		if err == nil {
			// Context arrives before the real agent reads its instructions, including
			// worktrees created through the Orca UI with an uncommitted setup config.
			previous := os.Stdout
			os.Stdout = os.Stderr
			err = a.Sync([]string{strings.TrimSpace(root)})
			os.Stdout = previous
			if err != nil {
				return err
			}
		}
	}
	dir, _ := os.Getwd()
	root, gitErr := shared.Output(dir, "git", "rev-parse", "--show-toplevel")
	if gitErr == nil {
		if _, err := a.shared().CapabilityProject(root); err == nil {
			var overrides map[string]string
			var err error
			argv, overrides, err = driver.Launch(root, argv, administrative)
			if err != nil {
				return err
			}
			if !administrative {
				projects, err := a.relatedAgentProjects(root)
				if err != nil {
					return err
				}
				argv = relatedAgentArguments(driver, argv, projects)
			}
			for key, value := range overrides {
				previous, existed := os.LookupEnv(key)
				if err := os.Setenv(key, value); err != nil {
					return err
				}
				defer func(key, previous string, existed bool) {
					if existed {
						_ = os.Setenv(key, previous)
					} else {
						_ = os.Unsetenv(key)
					}
				}(key, previous, existed)
			}
		}
	}
	return shared.Run("", real, argv...)
}
