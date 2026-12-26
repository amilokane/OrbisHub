package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"

	p "github.com/orbishub/orbishub/internal/protocol"
)

const (
	generationA        = "generation-a"
	generationB        = "generation-b"
	disabledGeneration = "disabled"
)

func syncDirectory(dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	file, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(file.Sync(), file.Close())
}

func (k *managed) recoverGeneration() error {
	marker, err := os.ReadFile(filepath.Join(k.root, "current"))
	if errors.Is(err, os.ErrNotExist) {
		k.dir = k.root
		return nil
	}
	k.dir = filepath.Join(k.root, disabledGeneration)
	if err != nil {
		return err
	}
	switch string(marker) {
	case disabledGeneration:
		return nil
	case generationA, generationB:
		dir := filepath.Join(k.root, string(marker))
		for _, name := range []string{"config.json", "config.hash", "certs"} {
			info, err := os.Lstat(filepath.Join(dir, name))
			if err != nil {
				return fmt.Errorf("incomplete kernel generation: %w", err)
			}
			if info.IsDir() != (name == "certs") || info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("invalid kernel generation file %s", name)
			}
		}
		k.dir = dir
		return nil
	default:
		return errors.New("invalid kernel generation marker")
	}
}

func (k *managed) stageGeneration(ctx context.Context, config p.PushKernelConfigPayload, version string) (string, error) {
	if err := os.MkdirAll(k.root, 0700); err != nil {
		return "", err
	}
	stage := filepath.Join(k.root, generationA)
	if stage == k.dir {
		stage = filepath.Join(k.root, generationB)
	}
	if err := os.RemoveAll(stage); err != nil {
		return "", err
	}
	certs := filepath.Join(stage, "certs")
	if err := os.MkdirAll(certs, 0700); err != nil {
		return "", err
	}
	for _, pair := range config.Certificates {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		base := filepath.Join(certs, fmt.Sprint(pair.ID))
		if err := writeFileAtomic(base+".crt", []byte(pair.CertPEM), 0600); err != nil {
			return "", err
		}
		if err := writeFileAtomic(base+".key", []byte(pair.KeyPEM), 0600); err != nil {
			return "", err
		}
	}
	local, err := inject(config.KernelType, config.Config, version, config.StatsUserIDs, stage)
	if err != nil {
		return "", err
	}
	path := filepath.Join(stage, "config.json")
	if err := writeFileAtomic(path, local, 0600); err != nil {
		return "", err
	}
	if err := writeFileAtomic(filepath.Join(stage, "config.hash"), []byte(k.hashPrefix()+config.ConfigHash), 0600); err != nil {
		return "", err
	}
	preflight, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := k.driver.Validate(preflight, k.bin, path); err != nil {
		return "", err
	}
	for _, dir := range []string{certs, stage, k.root} {
		if err := syncDirectory(dir); err != nil {
			return "", err
		}
	}
	return stage, ctx.Err()
}

func (k *managed) disableGeneration() error {
	if k.root == "" {
		return nil
	}
	if _, err := os.Stat(k.root); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err := writeFileAtomic(filepath.Join(k.root, "current"), []byte(disabledGeneration), 0600); err != nil {
		return err
	}
	k.dir = filepath.Join(k.root, disabledGeneration)
	if err := syncDirectory(k.root); err != nil {
		return err
	}
	var cleanup error
	for _, name := range []string{"config.json", "config.hash", "config.bak.json"} {
		if err := os.Remove(filepath.Join(k.root, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			cleanup = errors.Join(cleanup, err)
		}
	}
	for _, slot := range []string{generationA, generationB} {
		cleanup = errors.Join(cleanup, os.RemoveAll(filepath.Join(k.root, slot)))
	}
	return cleanup
}
