package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/tevfik/gleann/pkg/configpath"
	"github.com/tevfik/gleann/pkg/gleann"
)

// cmdPlugin handles `gleann plugin <subcommand>` for managing installed
// plugins. Installation/uninstallation still lives in the TUI; this CLI
// surface exists so users can script status checks and version updates.
//
// Subcommands:
//
//	list                       Show registered plugins with version + status
//	update [name]              git pull + (rebuild) for a single plugin
//	                           or all repo-installed plugins when omitted
//	info <name>                Fetch /info from the plugin's HTTP endpoint
//
// Plugins installed via `gleann tui` live under
//
//	~/.gleann/plugins/_repos/<repo-name>
//
// and `update` runs `git fetch --tags && git reset --hard origin/<branch>`
// followed by the plugin-specific build/install command discovered from
// the registry (the Command field's first entry, typically the binary).
func cmdPlugin(args []string) {
	if len(args) == 0 {
		pluginUsage()
		exitFunc(1)
	}
	if args[0] == "help" || args[0] == "-h" || args[0] == "--help" || wantsHelpIn(args[1:], pluginFlagSets[args[0]]) {
		pluginUsage()
		return
	}
	if fs, ok := pluginFlagSets[args[0]]; ok {
		rejectUnknownFlags("plugin "+args[0], args[1:], fs)
	}
	switch args[0] {
	case "list", "ls":
		pluginList()
	case "install", "add":
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "usage: gleann plugin install <name>")
			exitFunc(1)
		}
		pluginInstall(args[1:])
	case "update", "upgrade":
		pluginUpdate(args[1:])
	case "info":
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "usage: gleann plugin info <name>")
			exitFunc(1)
		}
		pluginInfo(args[1])
	case "models":
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "usage: gleann plugin models <name> [list|download|verify] [flags...]")
			exitFunc(1)
		}
		pluginModels(args[1], args[2:])
	case "help", "-h", "--help":
		pluginUsage()
	default:
		fmt.Fprintf(os.Stderr, "unknown plugin subcommand: %s\n\n", args[0])
		pluginUsage()
		exitFunc(1)
	}
}

func pluginUsage() {
	fmt.Println(`gleann plugin — manage installed plugins

Usage:
  gleann plugin list                Show registered plugins + live status
  gleann plugin install <name>      Install & register plugin via CLI
  gleann plugin info <name>         Fetch live /info from a plugin
  gleann plugin models <name> [...] Manage local models for a plugin (list, download, verify)
  gleann plugin update [name]       update installed plugins from their latest release
                                    (--check only reports, --force reinstalls)

Plugins are auto-discovered from ~/.gleann/plugins.json. Audio and document
plugins are auto-wired into the pipeline by capability.`)
}

func pluginList() {
	mgr, err := gleann.NewPluginManager()
	if err != nil || mgr == nil {
		fmt.Fprintf(os.Stderr, "could not load plugins: %v\n", err)
		exitFunc(1)
	}
	defer mgr.Close()
	if len(mgr.Registry.Plugins) == 0 {
		fmt.Println("No plugins installed. Run `gleann tui` and open the Plugins panel.")
		return
	}
	rows := make([]string, 0, len(mgr.Registry.Plugins))
	for i := range mgr.Registry.Plugins {
		p := &mgr.Registry.Plugins[i]
		status := "stopped"
		schema := p.SchemaVersion
		ver := p.Version
		if h, err := mgr.PingPlugin(p); err == nil && h != nil {
			if h.Ready {
				status = "ready"
			} else {
				status = "loading"
			}
			if h.SchemaVersion > 0 {
				schema = h.SchemaVersion
			}
			if h.Version != "" {
				ver = h.Version
			}
		}
		if ver == "" {
			ver = "?"
		}
		schemaStr := "?"
		if schema > 0 {
			schemaStr = fmt.Sprintf("v%d", schema)
		}
		caps := strings.Join(p.Capabilities, ",")
		rows = append(rows, fmt.Sprintf("%-26s  %-8s  schema=%-3s  version=%-10s  %s",
			p.Name, status, schemaStr, ver, caps))
	}
	sort.Strings(rows)
	fmt.Println("NAME                          STATUS    SCHEMA      VERSION        CAPABILITIES")
	for _, r := range rows {
		fmt.Println(r)
	}
}

func pluginInfo(name string) {
	mgr, err := gleann.NewPluginManager()
	if err != nil || mgr == nil {
		fmt.Fprintf(os.Stderr, "could not load plugins: %v\n", err)
		exitFunc(1)
	}
	defer mgr.Close()
	var target *gleann.Plugin
	for i := range mgr.Registry.Plugins {
		if mgr.Registry.Plugins[i].Name == name {
			target = &mgr.Registry.Plugins[i]
			break
		}
	}
	if target == nil {
		fmt.Fprintf(os.Stderr, "plugin %q not registered\n", name)
		exitFunc(1)
	}
	info, err := mgr.FetchPluginInfo(target)
	if err != nil {
		fmt.Fprintf(os.Stderr, "could not reach %s: %v\n", name, err)
		fmt.Fprintln(os.Stderr, "(start it manually or run `gleann build` once to auto-start)")
		exitFunc(1)
	}
	fmt.Printf("Name           %s\n", info.Name)
	fmt.Printf("Version        %s\n", info.Version)
	fmt.Printf("SchemaVersion  %d\n", info.SchemaVersion)
	fmt.Printf("Capabilities   %s\n", strings.Join(info.Capabilities, ", "))
	fmt.Printf("Extensions     %s\n", strings.Join(info.Extensions, ", "))
}

// pluginUpdate runs `git pull --tags --rebase` in each repo-installed
// plugin's source directory. Binary-only installs (no _repos/ dir) are
// skipped with a notice.
func pluginUpdate(args []string) {
	check, force := false, false
	var names []string
	for _, a := range args {
		switch a {
		case "--check":
			check = true
		case "--force":
			force = true
		default:
			names = append(names, a)
		}
	}
	handled := updateReleasePlugins(names, check, force)
	if check {
		return
	}
	cfgDir, err := configpath.GetConfigDir()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		exitFunc(1)
	}
	reposDir := filepath.Join(cfgDir, "plugins", "_repos")
	entries, err := os.ReadDir(reposDir)
	if err != nil {
		if len(handled) == 0 {
			fmt.Fprintf(os.Stderr, "no plugin repos found under %s\n", reposDir)
			exitFunc(1)
		}
		return
	}

	wanted := map[string]bool{}
	for _, n := range names {
		wanted[n] = true
	}

	updated, skipped := 0, 0
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if len(wanted) > 0 && !wanted[e.Name()] {
			// Allow matching by short alias (gleann-sound vs gleann-plugin-sound).
			alt := strings.TrimPrefix(e.Name(), "gleann-plugin-")
			if !wanted["gleann-plugin-"+alt] && !wanted["gleann-"+alt] {
				continue
			}
		}
		if handled[e.Name()] {
			continue // already updated from its release binary
		}
		repoPath := filepath.Join(reposDir, e.Name())
		if _, err := os.Stat(filepath.Join(repoPath, ".git")); err != nil {
			fmt.Printf("[skip]   %s — not a git checkout\n", e.Name())
			skipped++
			continue
		}
		fmt.Printf("[update] %s\n", e.Name())
		if err := runGit(repoPath, "fetch", "--tags", "--prune"); err != nil {
			fmt.Fprintf(os.Stderr, "         fetch failed: %v\n", err)
			skipped++
			continue
		}
		// Find latest tag (if any) and check out; otherwise fast-forward to HEAD.
		tag, _ := gitOutput(repoPath, "describe", "--tags", "--abbrev=0")
		tag = strings.TrimSpace(tag)
		if tag != "" {
			if err := runGit(repoPath, "checkout", tag); err != nil {
				fmt.Fprintf(os.Stderr, "         checkout %s failed: %v\n", tag, err)
				continue
			}
			fmt.Printf("         checked out tag %s\n", tag)
		} else {
			if err := runGit(repoPath, "pull", "--ff-only"); err != nil {
				fmt.Fprintf(os.Stderr, "         pull failed: %v\n", err)
				continue
			}
		}
		updated++
	}

	fmt.Printf("\nDone. %d updated, %d skipped.\n", updated, skipped)
	fmt.Println("Tip: re-run `gleann tui` and reinstall the plugin if its binary needs rebuilding.")
}

func runGit(dir string, args ...string) error {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func gitOutput(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	return string(out), err
}

// pluginInstall clones and registers plugins via CLI. It tries every name and
// exits with 1 when one of them failed.
func pluginInstall(names []string) {
	cfgDir, err := configpath.GetConfigDir()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		exitFunc(1)
	}
	reposDir := filepath.Join(cfgDir, "plugins", "_repos")
	os.MkdirAll(reposDir, 0755)

	knownRepos := knownPluginRepos

	catalog := pluginCatalog()
	failed := false
	defer func() {
		if failed {
			exitFunc(1)
		}
	}()
	for _, name := range names {
		fullName := name
		if !strings.HasPrefix(fullName, "gleann-plugin-") {
			fullName = "gleann-plugin-" + name
		}
		// Catalog plugins install exactly like the TUI's Plugins panel does: release
		// binary or source build, registration, and the plugin's own model setup.
		// (Cloning the repo and running its main.py is only right for a Python plugin,
		// and gleann-plugin-docs still ships a legacy main.py next to its Go code.)
		if meta, ok := catalogPluginFor(name, catalog); ok {
			failed = !installCatalogPlugin(meta) || failed
			continue
		}
		repoURL, ok := knownRepos[name]
		if !ok {
			repoURL = knownRepos[fullName]
		}
		if repoURL == "" {
			if strings.HasPrefix(name, "http://") || strings.HasPrefix(name, "https://") || strings.HasPrefix(name, "git@") {
				repoURL = name
				parts := strings.Split(name, "/")
				fullName = strings.TrimSuffix(parts[len(parts)-1], ".git")
			} else {
				fmt.Fprintf(os.Stderr, "Unknown plugin %q. Known plugins: gleann-plugin-docs, gleann-plugin-sound, gleann-plugin-marker (archived) or a git URL.\n", name)
				failed = true
				continue
			}
		}

		if archivedPlugins[fullName] {
			fmt.Fprintf(os.Stderr, "[install] warning: %s is archived and no longer maintained; gleann-plugin-docs replaces it.\n", fullName)
		}

		targetDir := filepath.Join(reposDir, fullName)
		if _, err := os.Stat(targetDir); os.IsNotExist(err) {
			// Also check workspace directory
			home, _ := os.UserHomeDir()
			wsDir := filepath.Join(home, ".openclaw", "workspace", fullName)
			if _, wsErr := os.Stat(wsDir); wsErr == nil {
				targetDir = wsDir
			} else {
				fmt.Printf("[install] Cloning %s into %s...\n", repoURL, targetDir)
				if err := exec.Command("git", "clone", repoURL, targetDir).Run(); err != nil {
					fmt.Fprintf(os.Stderr, "failed to clone %s: %v\n", repoURL, err)
					failed = true
					continue
				}
			}
		} else {
			fmt.Printf("[install] Plugin repository already present at %s\n", targetDir)
		}

		// Run python main.py --install inside plugin directory if present
		mainPy := filepath.Join(targetDir, "main.py")
		if _, err := os.Stat(mainPy); err == nil {
			venvPython := filepath.Join(targetDir, ".venv", "bin", "python")
			if _, err := os.Stat(venvPython); os.IsNotExist(err) {
				venvPython = "python3"
			}
			cmd := exec.Command(venvPython, "main.py", "--install")
			cmd.Dir = targetDir
			cmd.Stdout = os.Stdout
			cmd.Stderr = os.Stderr
			if err := cmd.Run(); err != nil {
				fmt.Fprintf(os.Stderr, "failed to register plugin %s: %v\n", fullName, err)
				failed = true
			} else {
				fmt.Printf("✓ Plugin %s registered successfully!\n", fullName)
			}
		}
	}
}

// knownPluginRepos maps plugin names and their short aliases to the repository
// `gleann plugin install` clones.
var knownPluginRepos = map[string]string{
	"gleann-plugin-marker": "https://github.com/tevfik/gleann-plugin-marker",
	"gleann-plugin-docs":   "https://github.com/tevfik/gleann-plugin-docs",
	"gleann-plugin-sound":  "https://github.com/tevfik/gleann-plugin-sound",
	"marker":               "https://github.com/tevfik/gleann-plugin-marker",
	"docs":                 "https://github.com/tevfik/gleann-plugin-docs",
	"sound":                "https://github.com/tevfik/gleann-plugin-sound",
}

// archivedPlugins are still installable from their (read-only) repository but
// are no longer listed in the catalog.
var archivedPlugins = map[string]bool{"gleann-plugin-marker": true}

// catalogPluginFor resolves a plugin name or short alias ("docs", "gleann-docs",
// "gleann-plugin-docs") to its catalog entry.
func catalogPluginFor(name string, catalog []gleann.PluginMeta) (gleann.PluginMeta, bool) {
	short := strings.TrimPrefix(strings.TrimPrefix(name, "gleann-plugin-"), "gleann-")
	for _, m := range catalog {
		if m.Name == name || m.Name == "gleann-plugin-"+short {
			return m, true
		}
	}
	return gleann.PluginMeta{}, false
}

// installCatalogPlugin runs gleann.InstallPlugin, prints its progress and
// reports whether it worked.
func installCatalogPlugin(meta gleann.PluginMeta) bool {
	progress := make(chan string, 16)
	done := make(chan struct{})
	go func() {
		for line := range progress {
			fmt.Println("[install]", line)
		}
		close(done)
	}()
	out, err := installPlugin(meta, progress)
	close(progress)
	<-done
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to install %s: %v\n", meta.Name, err)
		return false
	}
	fmt.Printf("✓ %s\n", out)
	offerPluginTools(meta.Name)
	return true
}

// pluginModels executes the `models` subcommand of a target plugin binary.
func pluginModels(name string, subArgs []string) {
	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		exitFunc(1)
	}

	fullName := name
	if !strings.HasPrefix(fullName, "gleann-plugin-") {
		fullName = "gleann-plugin-" + name
	}

	binaryPath := ""

	// 1. Try ~/.gleann/plugins.json
	if reg, err := gleann.LoadPlugins(); err == nil {
		for _, p := range reg.Plugins {
			if p.Name == name || p.Name == fullName || strings.TrimPrefix(p.Name, "gleann-plugin-") == name {
				if len(p.Command) > 0 && p.Command[0] != "" {
					binaryPath = p.Command[0]
					break
				}
			}
		}
	}

	// 2. Candidate paths
	if binaryPath == "" || !fileExists(binaryPath) {
		cfgDir, _ := configpath.GetConfigDir()
		if cfgDir == "" {
			cfgDir = filepath.Join(home, ".gleann")
		}
		candidates := []string{
			filepath.Join(cfgDir, "plugins", fullName, fullName),
			filepath.Join(cfgDir, "plugins", fullName, "bin", fullName),
			filepath.Join(cfgDir, "plugins", fullName, "build", fullName),
			filepath.Join(cfgDir, "plugins", "_repos", fullName, fullName),
			filepath.Join(cfgDir, "plugins", "_repos", fullName, "bin", fullName),
			filepath.Join(cfgDir, "plugins", "_repos", fullName, "build", fullName),
			filepath.Join(home, "WORKSPACE", "gleann_plugin", fullName, "bin", fullName),
			filepath.Join(home, "WORKSPACE", "gleann_plugin", fullName, "build", fullName),
		}
		for _, cand := range candidates {
			if fileExists(cand) {
				binaryPath = cand
				break
			}
		}
	}

	if binaryPath == "" || !fileExists(binaryPath) {
		fmt.Fprintf(os.Stderr, "plugin binary for %q not found. Install it first with `gleann plugin install %s`.\n", name, name)
		exitFunc(1)
	}

	args := append([]string{"models"}, subArgs...)
	if len(subArgs) == 0 {
		args = append(args, "list")
	}

	cmd := exec.Command(binaryPath, args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin
	if err := cmd.Run(); err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			exitFunc(exitErr.ExitCode())
		}
		fmt.Fprintf(os.Stderr, "failed to run %s models: %v\n", filepath.Base(binaryPath), err)
		exitFunc(1)
	}
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
