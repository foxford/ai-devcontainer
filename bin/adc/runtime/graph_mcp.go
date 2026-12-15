package runtime

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func graphTools() []stdioTool {
	tools := []stdioTool{}
	for _, entry := range []struct {
		name, description string
		fields            []string
	}{{"query", "Найти связи и исходники по вопросу об архитектуре", []string{"question"}}, {"explain", "Показать узел и его связи", []string{"node"}}, {"path", "Найти путь между двумя узлами", []string{"from", "to"}}, {"affected", "Найти узлы, зависящие от изменяемого узла", []string{"node"}}} {
		properties := map[string]any{}
		for _, field := range entry.fields {
			properties[field] = map[string]any{"type": "string", "minLength": 1, "maxLength": 4096}
		}
		tools = append(tools, stdioTool{"graphify_" + entry.name, entry.description, map[string]any{"type": "object", "properties": properties, "required": entry.fields, "additionalProperties": false}})
	}
	return tools
}
func graphArguments(name string, values map[string]string, root string) ([]string, error) {
	fields := map[string][]string{"graphify_query": {"question"}, "graphify_explain": {"node"}, "graphify_path": {"from", "to"}, "graphify_affected": {"node"}}
	keys, ok := fields[name]
	if !ok {
		return nil, errors.New("неизвестный инструмент Graphify")
	}
	if len(values) != len(keys) {
		return nil, errors.New("неверные аргументы Graphify")
	}
	args := []string{strings.TrimPrefix(name, "graphify_")}
	for _, key := range keys {
		value := strings.TrimSpace(values[key])
		if value == "" || len(value) > 4096 || strings.HasPrefix(value, "-") {
			return nil, fmt.Errorf("неверное поле %s", key)
		}
		args = append(args, value)
	}
	args = append(args, "--graph", filepath.Join(root, "graphify-out", "graph.json"))
	if name == "graphify_query" {
		args = append(args, "--budget", "1500")
	}
	return args, nil
}

func (a *App) GraphMCP(root string, input io.Reader, output io.Writer) error {
	project, err := a.mcpCheckout(root, "graphify")
	if err != nil {
		return err
	}
	root = project.RuntimePath
	call := func(name string, values map[string]string) (string, error) {
		args, err := graphArguments(name, values, root)
		if err != nil {
			return "", err
		}
		if !project.ReadOnly {
			if err = a.ensureGraph(root, false, io.Discard); err != nil {
				return "", err
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, "graphify", args...)
		cmd.Dir = root
		cmd.Env = replaceEnv(installerEnv("/home/node", toolsHome()), map[string]string{"GRAPHIFY_NO_AUTO_REFRESH": "1"})
		data, err := cmd.Output()
		return string(data), err
	}
	return serveGraphMCP(input, output, call)
}
func serveGraphMCP(input io.Reader, output io.Writer, call func(string, map[string]string) (string, error)) error {
	return serveStdioMCP(input, output, "adc-graphify", "Use the checkout graph for architecture and impact analysis, then verify relevant source files.", graphTools(), func(name string, args map[string]string) (string, error) {
		text, err := call(name, args)
		if err != nil {
			return "", fmt.Errorf("Graphify недоступна: %w. Используйте поиск и исходники.", err)
		}
		return text, nil
	})
}
