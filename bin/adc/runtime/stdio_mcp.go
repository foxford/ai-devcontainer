package runtime

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"

	shared "github.com/foxford/ai-devcontainer/bin/adc/internal"
)

type stdioRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}
type stdioTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Schema      map[string]any `json:"inputSchema"`
}

func serveStdioMCP(input io.Reader, output io.Writer, server, instructions string, tools []stdioTool, call func(string, map[string]string) (string, error)) error {
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	write := func(id json.RawMessage, result any, code int, message string) error {
		response := map[string]any{"jsonrpc": "2.0", "id": id}
		if code != 0 {
			response["error"] = map[string]any{"code": code, "message": message}
		} else {
			response["result"] = result
		}
		return json.NewEncoder(output).Encode(response)
	}
	for scanner.Scan() {
		var request stdioRequest
		if err := json.Unmarshal(scanner.Bytes(), &request); err != nil {
			if err = write(json.RawMessage("null"), nil, -32700, "Parse error"); err != nil {
				return err
			}
			continue
		}
		if len(request.ID) == 0 {
			continue
		}
		var result any
		code := 0
		message := ""
		if request.JSONRPC != "2.0" {
			code = -32600
			message = "Invalid Request"
		} else {
			switch request.Method {
			case "initialize":
				var params struct{ ProtocolVersion string }
				_ = json.Unmarshal(request.Params, &params)
				if params.ProtocolVersion == "" {
					params.ProtocolVersion = "2024-11-05"
				}
				result = map[string]any{"protocolVersion": params.ProtocolVersion, "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": server, "version": "1.0.0"}, "instructions": instructions}
			case "ping":
				result = map[string]any{}
			case "tools/list":
				result = map[string]any{"tools": tools}
			case "tools/call":
				var params struct {
					Name      string
					Arguments map[string]string
				}
				if err := json.Unmarshal(request.Params, &params); err != nil {
					code = -32602
					message = "Invalid params"
					break
				}
				text, err := call(params.Name, params.Arguments)
				if err != nil {
					text = err.Error()
				}
				result = map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}, "isError": err != nil}
			default:
				code = -32601
				message = "Method not found"
			}
		}
		if err := write(request.ID, result, code, message); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func (a *App) mcpCheckout(root, capability string) (shared.Project, error) {
	if err := a.shared().RequireRuntime(); err != nil {
		return shared.Project{}, err
	}
	absolute, err := filepath.Abs(root)
	if err != nil {
		return shared.Project{}, err
	}
	checkout, err := shared.Output(absolute, "git", "rev-parse", "--show-toplevel")
	if err != nil {
		return shared.Project{}, err
	}
	if filepath.Clean(absolute) != filepath.Clean(checkout) {
		return shared.Project{}, errors.New("MCP требует корень checkout")
	}
	root = checkout
	config, err := a.shared().Load()
	if err != nil {
		return shared.Project{}, err
	}
	project, err := a.FindCheckout(config, root)
	if err != nil {
		return shared.Project{}, err
	}
	project.RuntimePath = root
	caps, err := a.shared().ProjectCapabilities(project)
	if err != nil {
		return shared.Project{}, err
	}
	if !shared.Contains(caps, capability) {
		return shared.Project{}, errors.New("checkout не подключил capability " + capability)
	}
	return project, nil
}
