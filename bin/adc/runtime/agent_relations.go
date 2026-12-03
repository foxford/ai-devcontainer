package runtime

import (
	"fmt"
	"os"
	"path/filepath"

	shared "github.com/foxford/ai-devcontainer/bin/adc/internal"
)

// Directory-aware native adapters expand their existing permissions without
// replacing the user's sandbox, approval policy, or unrelated launch options.
type relatedDirectoryDriver interface {
	AdditionalDirectories([]string, []string) []string
}

func (codexDriver) AdditionalDirectories(args, directories []string) []string {
	// Root options are inherited by exec/review/resume in the pinned Codex CLI.
	result := []string{}
	for _, directory := range directories {
		result = append(result, "--add-dir", directory)
	}
	return append(result, args...)
}

func (claudeDriver) AdditionalDirectories(args, directories []string) []string {
	// Claude's --add-dir is variadic. Put it after the original options/prompt
	// but before an explicit --, so a positional prompt is not eaten as a path.
	options := []string{}
	for _, directory := range directories {
		options = append(options, "--add-dir", directory)
	}
	return appendAgentOptions(args, options)
}

func appendAgentOptions(args, options []string) []string {
	index := len(args)
	for i, arg := range args {
		if arg == "--" {
			index = i
			break
		}
	}
	result := append([]string{}, args[:index]...)
	result = append(result, options...)
	return append(result, args[index:]...)
}

func (a *App) relatedAgentProjects(root string) ([]shared.Project, error) {
	p, err := a.shared().CapabilityProject(root)
	if err != nil {
		return nil, err
	}
	c, err := a.shared().Load()
	if err != nil {
		return nil, err
	}
	projects, err := shared.RelatedProjects(c, p.ID)
	if err != nil {
		return nil, err
	}
	for i := range projects {
		path := projects[i].RuntimePath
		info, err := os.Stat(path)
		if err != nil || !info.IsDir() {
			return nil, fmt.Errorf("связанный проект %s недоступен по %s; выполните adc workspace start на хосте", projects[i].ID, path)
		}
		if _, err := os.Stat(filepath.Join(path, ".git")); err != nil {
			return nil, fmt.Errorf("по пути связанного проекта %s нет доступного Git checkout: %s; проверьте маунты через adc workspace start на хосте", projects[i].ID, path)
		}
		projects[i].RuntimePath = filepath.Clean(path)
	}
	return projects, nil
}

func relatedAgentArguments(driver agentDriver, args []string, projects []shared.Project) []string {
	adapter, ok := driver.(relatedDirectoryDriver)
	if !ok || len(projects) == 0 {
		return args
	}
	directories := []string{}
	for _, p := range projects {
		if !shared.Contains(directories, p.RuntimePath) {
			directories = append(directories, p.RuntimePath)
		}
	}
	return adapter.AdditionalDirectories(args, directories)
}

func relatedProjectInstructions(projects []shared.Project) string {
	if len(projects) == 0 {
		return "\n## Связанные проекты\n\nЯвных связей нет. Зарегистрировать связь: `adc project relate <id>`.\n"
	}
	result := "\n## Связанные проекты\n\nИспользуй файлы соседнего проекта по задаче. Перед работой прочитай его AGENTS.md; право записи не заменяет поручение пользователя на изменение проекта. Связи не запрещают доступ к остальным маунтам общей среды.\n\n"
	for _, p := range projects {
		mode := "read/write"
		if p.ReadOnly {
			mode = "read-only"
		}
		result += fmt.Sprintf("- `%s`: `%s` (%s); workspace: `/workspace/projects/%s`; инструкции: `%s/AGENTS.md`.\n", p.ID, p.RuntimePath, mode, p.ID, p.RuntimePath)
	}
	return result
}
