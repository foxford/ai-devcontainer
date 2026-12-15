package host

import (
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	shared "github.com/foxford/ai-devcontainer/bin/adc/internal"
)

const compilerVersion = "go1.26.1"

// Keep the pins in sync with both standalone bootstrap scripts.
var compilerSHA256 = map[string]string{
	"linux-amd64":   "031f088e5d955bab8657ede27ad4e3bc5b7c1ba281f05f245bcc304f327c987a",
	"linux-arm64":   "a290581cfe4fe28ddd737dde3095f3dbeb7f2e4065cab4eae44dfc53b760c2f7",
	"darwin-amd64":  "65773dab2f8cc4cd23d93ba6d0a805de150ca0b78378879292be0b903b8cdd08",
	"darwin-arm64":  "353df43a7811ce284c8938b5f3c7df40b7bfb6f56cb165b150bc40b5e2dd541f",
	"windows-amd64": "9b68112c913f45b7aebbf13c036721264bbba7e03a642f8f7490c561eebd1ecc",
	"windows-arm64": "c17e09676be0faad3cbed1c81bb02f38fb73e2f93d048571cc13730fe23f2d5b",
}

func (a *App) updateCompiler(fetch func(Artifact, string) error) (string, error) {
	root := filepath.Join(a.State, "toolchains", compilerVersion)
	name, ext := "go", ".tar.gz"
	if runtime.GOOS == "windows" {
		name, ext = "go.exe", ".zip"
	}
	path := filepath.Join(root, "go", "bin", name)
	if _, err := exec.LookPath(path); err == nil {
		return path, nil
	}
	if system, err := exec.LookPath("go"); err == nil {
		return system, nil
	}
	target := runtime.GOOS + "-" + runtime.GOARCH
	digest, ok := compilerSHA256[target]
	if !ok {
		return "", fmt.Errorf("установите Go для %s", target)
	}
	asset := Artifact{URL: "https://go.dev/dl/" + compilerVersion + "." + target + ext, SHA256: digest}
	fmt.Fprintln(timed(os.Stdout), "Компилятор ADC не найден. Восстанавливаю", compilerVersion, "в", root)
	if err := restoreCompiler(root, asset, fetch); err != nil {
		return "", err
	}
	return exec.LookPath(path)
}

func downloadCompiler(asset Artifact, archive string) error {
	return downloadWithOptions(&http.Client{Timeout: 15 * time.Minute}, asset, archive, downloadOptions{"Go", timed(os.Stdout), time.Sleep, time.Second})
}

func restoreCompiler(root string, asset Artifact, fetch func(Artifact, string) error) error {
	if err := os.MkdirAll(root, 0700); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(root, ".restore-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	archive := filepath.Join(stage, "archive")
	if err := fetch(asset, archive); err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		err = extractZip(archive, stage)
	} else {
		err = shared.Run("", "tar", "-xzf", archive, "-C", stage)
	}
	if err != nil {
		return fmt.Errorf("распаковка Go: %w", err)
	}
	// Publish only the verified tree. Never merge into a partial installation.
	dest := filepath.Join(root, "go")
	return publishCompiler(filepath.Join(stage, "go"), dest)
}

func publishCompiler(source, dest string) error {
	var backup string
	if _, err := os.Lstat(dest); err == nil {
		dir, err := os.MkdirTemp(filepath.Dir(dest), ".previous-*")
		if err != nil {
			return err
		}
		backup = filepath.Join(dir, "go")
		if err := os.Rename(dest, backup); err != nil {
			os.Remove(dir)
			return err
		}
		fmt.Fprintln(timed(os.Stdout), "Прежний каталог Go сохранён в", backup)
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.Rename(source, dest); err != nil {
		if backup != "" {
			if rollback := os.Rename(backup, dest); rollback != nil {
				return fmt.Errorf("установка Go: %w; восстановление %s: %v", err, backup, rollback)
			}
			os.Remove(filepath.Dir(backup))
		}
		return fmt.Errorf("установка Go в %s: %w", dest, err)
	}
	return nil
}
