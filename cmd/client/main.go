package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"

	"kitchensync/internal/client"
)

func main() {
	cfgDir, _ := os.UserConfigDir()
	defaultCfg := filepath.Join(cfgDir, "kitchensync", "client.json")
	cfgPath := flag.String("config", defaultCfg, "path to client config file")
	flag.Parse()

	args := flag.Args()
	if len(args) == 0 {
		fmt.Println("Usage: kitchensync-client [--config path] <pair|folders|map|sync>")
		os.Exit(1)
	}

	ctx := context.Background()
	switch args[0] {
	case "pair":
		if len(args) < 2 {
			log.Fatal("Usage: kitchensync-client pair <kitchensync://pair?...> [device-name]")
		}
		name, _ := os.Hostname()
		if len(args) >= 3 {
			name = args[2]
		}
		c, err := client.Pair(ctx, nil, args[1], name)
		if err != nil {
			log.Fatalf("pair failed: %v", err)
		}
		if err := saveConfig(*cfgPath, c.Config); err != nil {
			log.Fatalf("save config: %v", err)
		}
		fmt.Printf("Paired as %q (ID: %s). Config saved to %s\n", c.Config.DeviceName, c.Config.DeviceID, *cfgPath)

	case "folders":
		c := mustLoad(*cfgPath)
		folders, err := c.ListFolders(ctx)
		if err != nil {
			log.Fatal(err)
		}
		for _, f := range folders {
			local := c.Config.Folders[f.FolderID]
			if local == "" {
				local = "(unmapped)"
			}
			fmt.Printf("%s  %-20s  mode=%-12s  seq=%d  local=%s\n", f.FolderID, f.Label, f.Mode, f.CurrentSeq, local)
		}

	case "map":
		if len(args) < 3 {
			log.Fatal("Usage: kitchensync-client map <folder-id> <local-dir>")
		}
		c := mustLoad(*cfgPath)
		abs, err := filepath.Abs(args[2])
		if err != nil {
			log.Fatal(err)
		}
		c.Config.Folders[args[1]] = abs
		if err := saveConfig(*cfgPath, c.Config); err != nil {
			log.Fatal(err)
		}
		fmt.Printf("Mapped folder %s -> %s\n", args[1], abs)

	case "sync":
		c := mustLoad(*cfgPath)
		basePath := *cfgPath + ".base.json"
		loadBase(basePath, &c.Base)
		folders, err := c.ListFolders(ctx)
		if err != nil {
			log.Fatal(err)
		}
		for _, f := range folders {
			localDir, ok := c.Config.Folders[f.FolderID]
			if !ok {
				continue
			}
			sum, err := c.SyncFolder(ctx, f, localDir)
			if err != nil {
				log.Printf("sync %s error: %v", f.Label, err)
				continue
			}
			fmt.Printf("Synced %s (%s): down=%d up=%d del=%d conflicts=%d blocked=%d errors=%d\n",
				f.Label, f.Mode, sum.Downloaded, sum.Uploaded, sum.Deleted, sum.Conflicts, sum.Blocked, sum.Errors)
		}
		saveBase(basePath, c.Base)

	default:
		log.Fatalf("unknown command: %s", args[0])
	}
}

func mustLoad(path string) *client.Client {
	b, err := os.ReadFile(path)
	if err != nil {
		log.Fatalf("read config %s: %v", path, err)
	}
	var cfg client.Config
	if err := json.Unmarshal(b, &cfg); err != nil {
		log.Fatalf("parse config: %v", err)
	}
	return client.New(cfg)
}

func saveConfig(path string, cfg client.Config) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o600)
}

func loadBase(path string, dst *client.BaseSnapshot) {
	b, err := os.ReadFile(path)
	if err == nil {
		_ = json.Unmarshal(b, dst)
	}
}

func saveBase(path string, base client.BaseSnapshot) {
	b, err := json.Marshal(base)
	if err == nil {
		_ = os.WriteFile(path, b, 0o600)
	}
}
