package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"

	"teampulse/internal/config"
	"teampulse/internal/secure"
	"teampulse/internal/storage"
)

var revision string

func buildRevision() string {
	if revision != "" {
		return revision
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		rev := info.Main.Version
		for _, s := range info.Settings {
			if s.Key == "vcs.revision" {
				rev = s.Value
			}
			if s.Key == "vcs.modified" && s.Value == "true" {
				rev += "-dirty"
			}
		}
		if rev != "" {
			return rev
		}
	}
	return "local"
}

func snapshotCmd(ctx context.Context, cmd string, args []string) error {
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	var src, out string
	if cmd != "backup" {
		fs.StringVar(&src, "in", "", "каталог резервной копии")
	}
	if cmd != "verify" {
		fs.StringVar(&out, "out", "", "новый каталог результата")
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || cmd != "backup" && src == "" || cmd != "verify" && out == "" {
		return errors.New("укажите каталоги согласно -help")
	}
	dir := strings.TrimSpace(os.Getenv("DATA_DIR"))
	if dir == "" {
		dir = "./data"
	}
	key, err := config.ExistingSecret(dir)
	if err != nil {
		return err
	}
	box, err := secure.NewBox(key)
	if err != nil {
		return err
	}
	var meta storage.Snapshot
	if cmd == "backup" {
		db := strings.TrimSpace(os.Getenv("DB_PATH"))
		if db == "" {
			db = filepath.Join(dir, "teampulse.db")
		}
		meta, err = storage.Backup(ctx, db, out, buildRevision(), box)
	} else if cmd == "restore" && os.Getenv("APP_SECRET") == "" {
		meta, err = storage.RestoreWithKeyFile(ctx, src, out, key)
	} else {
		meta, err = storage.Restore(ctx, src, out, box)
	}
	if err != nil {
		return err
	}
	fmt.Printf("%s OK · %s · schema %d · %s\n", cmd, meta.Created.Format("2006-01-02T15:04:05Z"), meta.Schema, meta.Revision)
	return nil
}
