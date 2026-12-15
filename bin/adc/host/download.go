package host

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

type downloadOptions struct {
	label    string
	out      io.Writer
	pause    func(time.Duration)
	interval time.Duration
}

func download(client *http.Client, asset Artifact, dest string) error {
	return downloadWithOptions(client, asset, dest, downloadOptions{"Orca", timed(os.Stdout), time.Sleep, time.Second})
}

func downloadWithOptions(client *http.Client, asset Artifact, dest string, options downloadOptions) error {
	if digest, err := hex.DecodeString(asset.SHA256); err != nil || len(digest) != sha256.Size || !strings.HasPrefix(asset.URL, "https://") {
		return errors.New("артефакт требует HTTPS и SHA-256")
	}
	if f, err := os.Open(dest); err == nil {
		fmt.Fprintln(options.out, options.label+": проверка SHA-256 сохранённого пакета")
		h := sha256.New()
		_, err = io.Copy(h, f)
		closeErr := f.Close()
		if err == nil && closeErr == nil && hex.EncodeToString(h.Sum(nil)) == asset.SHA256 {
			fmt.Fprintln(options.out, options.label+": SHA-256 подтверждён, использую сохранённый пакет")
			return nil
		}
	}
	const attempts = 5
	for attempt := 1; attempt <= attempts; attempt++ {
		fmt.Fprintf(options.out, "%s: загрузка, попытка %d/%d — подключение\n", options.label, attempt, attempts)
		retry, err := downloadAttempt(client, asset, dest, options)
		if err == nil {
			return nil
		}
		if !retry || attempt == attempts {
			return fmt.Errorf("загрузка %s, попытка %d/%d: %w", options.label, attempt, attempts, err)
		}
		delay := time.Second << (attempt - 1)
		fmt.Fprintf(options.out, "%s: %v; повтор через %s (скачивание начнётся заново)\n", options.label, err, delay)
		options.pause(delay)
	}
	return nil
}

func transientDownloadError(err error) bool {
	var networkError net.Error
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.As(err, &networkError) && (networkError.Timeout() || networkError.Temporary())
}

func downloadAttempt(client *http.Client, asset Artifact, dest string, options downloadOptions) (bool, error) {
	progress := &downloadProgress{label: options.label, out: options.out, started: time.Now()}
	stop := progress.start(options.interval)
	// Join the reporter before printing another stage or returning to the caller.
	defer func() { stop() }()
	resp, err := client.Get(asset.URL)
	if err != nil {
		return transientDownloadError(err), fmt.Errorf("подключение: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode == 408 || resp.StatusCode == 429 || resp.StatusCode >= 500 && resp.StatusCode < 600, fmt.Errorf("сервер загрузки: HTTP %d", resp.StatusCode)
	}
	progress.total.Store(resp.ContentLength)
	progress.connected.Store(true)
	if err = os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
		return false, err
	}
	f, err := os.CreateTemp(filepath.Dir(dest), ".download-*")
	if err != nil {
		return false, err
	}
	defer os.Remove(f.Name())
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(f, h, progress), io.LimitReader(resp.Body, 2<<30))
	closeErr := f.Close()
	stop()
	stop = func() {}
	progress.print(time.Now())
	if err != nil {
		return transientDownloadError(err), fmt.Errorf("передача прервана после %d байт: %w", progress.received.Load(), err)
	}
	if closeErr != nil {
		return false, closeErr
	}
	if resp.ContentLength > 0 && progress.received.Load() != resp.ContentLength {
		return true, fmt.Errorf("передача неполная: получено %d из %d байт: %w", progress.received.Load(), resp.ContentLength, io.ErrUnexpectedEOF)
	}
	fmt.Fprintln(options.out, options.label+": проверка SHA-256 загруженного пакета")
	if hex.EncodeToString(h.Sum(nil)) != asset.SHA256 {
		return false, errors.New("SHA-256 не совпадает; артефакт не установлен")
	}
	if err := os.Rename(f.Name(), dest); err != nil {
		return false, err
	}
	fmt.Fprintln(options.out, options.label+": SHA-256 подтверждён")
	return false, nil
}

type downloadProgress struct {
	label     string
	out       io.Writer
	started   time.Time
	received  atomic.Int64
	total     atomic.Int64
	connected atomic.Bool
}

func (p *downloadProgress) Write(data []byte) (int, error) {
	p.received.Add(int64(len(data)))
	return len(data), nil
}

func (p *downloadProgress) start(interval time.Duration) func() {
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case now := <-ticker.C:
				p.print(now)
			case <-stop:
				return
			}
		}
	}()
	return func() { close(stop); <-done }
}

func (p *downloadProgress) print(now time.Time) {
	elapsed := now.Sub(p.started)
	if !p.connected.Load() {
		fmt.Fprintf(p.out, "%s: ожидание ответа сервера, прошло %s\n", p.label, elapsed.Round(time.Second))
		return
	}
	received, total := p.received.Load(), p.total.Load()
	seconds := elapsed.Seconds()
	if seconds <= 0 {
		seconds = 0.001
	}
	const mb = 1024 * 1024
	if total > 0 {
		fmt.Fprintf(p.out, "%s: %.1f / %.1f МиБ (%.0f%%), в среднем %.1f МиБ/с, прошло %s\n", p.label, float64(received)/mb, float64(total)/mb, 100*float64(received)/float64(total), float64(received)/mb/seconds, elapsed.Round(time.Second))
	} else {
		fmt.Fprintf(p.out, "%s: %.1f МиБ, размер неизвестен, в среднем %.1f МиБ/с, прошло %s\n", p.label, float64(received)/mb, float64(received)/mb/seconds, elapsed.Round(time.Second))
	}
}
