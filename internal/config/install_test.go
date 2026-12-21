package config

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/ADIX7/alma2/internal/testutil"
)

func loadModuleYAML(t *testing.T, yamlText string) *Module {
	t.Helper()
	f := testutil.NewFixture(t)
	moduleDir := filepath.Join(f.Repository, "mod")
	f.WriteFile(t, "repository/mod/.alma.yml", yamlText)
	module, err := LoadModule(moduleDir)
	if err != nil {
		t.Fatalf("LoadModule: %v", err)
	}
	return module
}

func TestLoadInstallForms(t *testing.T) {
	module := loadModuleYAML(t, `platforms:
  - platform: default
    install:
      repo: owner/tool
      dir: ~/.local/bin
      binaries: [tool, helper]
      strip: 1
  - platform: windows-x64
    install: winget install owner.tool
`)
	if len(module.Platforms) != 2 {
		t.Fatalf("sections: %d", len(module.Platforms))
	}
	app := module.Platforms[0].Install
	if app == nil || app.Shell != nil || app.App == nil {
		t.Fatalf("app mapping lost: %+v", app)
	}
	if app.App.Repo != "owner/tool" || *app.App.Dir != "~/.local/bin" || len(app.App.Binaries) != 2 || *app.App.Strip != 1 {
		t.Fatalf("app values: %+v", app.App)
	}
	shell := module.Platforms[1].Install
	if shell == nil || shell.App != nil || shell.Shell == nil || *shell.Shell != "winget install owner.tool" {
		t.Fatalf("shell form lost: %+v", shell)
	}
}

func TestLoadInstallPrerelease(t *testing.T) {
	module := loadModuleYAML(t, `platforms:
  - platform: default
    install:
      repo: owner/tool
  - platform: linux-alpine
    install:
      prerelease: true
  - platform: windows-x64
    install:
      prerelease: false
`)
	base, err := Select(module, "linux-x64")
	if err != nil {
		t.Fatal(err)
	}
	if base.Install.App.Prerelease != nil {
		t.Fatalf("unset prerelease must stay nil: %+v", base.Install.App)
	}
	alpine, err := Select(module, "linux-alpine-x64")
	if err != nil {
		t.Fatal(err)
	}
	if alpine.Install.App.Prerelease == nil || !*alpine.Install.App.Prerelease {
		t.Fatalf("prerelease not merged: %+v", alpine.Install.App)
	}
	windows, err := Select(module, "windows-x64")
	if err != nil {
		t.Fatal(err)
	}
	if windows.Install.App.Prerelease == nil || *windows.Install.App.Prerelease {
		t.Fatalf("explicit false must be present and false: %+v", windows.Install.App)
	}
}

func TestInvalidInstallYAML(t *testing.T) {
	cases := []struct{ name, yaml, message string }{
		{"unknown app field", "platforms: [{platform: default, install: {repo: a/b, typo: 1}}]\n", "install field typo not found"},
		{"numeric repo", "platforms: [{platform: default, install: {repo: 42}}]\n", "repo must be a string"},
		{"non-numeric strip", "platforms: [{platform: default, install: {repo: a/b, strip: x}}]\n", "strip must be an integer"},
		{"negative strip", "platforms: [{platform: default, install: {repo: a/b, strip: -1}}]\n", "non-negative"},
		{"numeric binaries", "platforms: [{platform: default, install: {repo: a/b, binaries: [1]}}]\n", "must be strings"},
		{"sequence install", "platforms: [{platform: default, install: [a]}]\n", "string or an app mapping"},
		{"duplicate app field", "platforms: [{platform: default, install: {repo: a/b, repo: c/d}}]\n", "already defined"},
		{"non-bool prerelease", "platforms: [{platform: default, install: {repo: a/b, prerelease: yes-ish}}]\n", "prerelease must be a boolean"},
		{"numeric prerelease", "platforms: [{platform: default, install: {repo: a/b, prerelease: 1}}]\n", "prerelease must be a boolean"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			f := testutil.NewFixture(t)
			f.WriteFile(t, "repository/mod/.alma.yml", tt.yaml)
			_, err := LoadModule(filepath.Join(f.Repository, "mod"))
			if err == nil || !strings.Contains(err.Error(), tt.message) {
				t.Fatalf("error = %v; want %q", err, tt.message)
			}
		})
	}
}

func TestSelectMergesAppInstallFields(t *testing.T) {
	module := loadModuleYAML(t, `platforms:
  - platform: default
    install:
      repo: owner/tool
      dir: ~/.local/bin
      binaries: [tool]
  - platform: linux
    install:
      asset: "*linux*"
  - platform: linux-alpine
    install:
      asset: "*linux-musl*"
      version: v1.2.3
`)
	settings, err := Select(module, "linux-alpine-x64")
	if err != nil {
		t.Fatal(err)
	}
	if settings.Install == nil || settings.Install.Shell != nil || settings.Install.App == nil {
		t.Fatalf("merged install: %+v", settings.Install)
	}
	app := settings.Install.App
	if app.Repo != "owner/tool" || *app.Dir != "~/.local/bin" || len(app.Binaries) != 1 || app.Asset != "*linux-musl*" || app.Version != "v1.2.3" {
		t.Fatalf("merged app: %+v", app)
	}
	// The unmerged linux section keeps the linux asset.
	plain, err := Select(module, "linux-x64")
	if err != nil {
		t.Fatal(err)
	}
	if plain.Install.App.Asset != "*linux*" || plain.Install.App.Version != "" {
		t.Fatalf("linux app: %+v", plain.Install.App)
	}
}

func TestSelectRejectsMixedInstallForms(t *testing.T) {
	for _, pair := range [][2]string{
		{"shell string", "app mapping"},
		{"app mapping", "shell string"},
	} {
		first, second := pair[0], pair[1]
		t.Run(first+" then "+second, func(t *testing.T) {
			base := "platforms:\n  - platform: default\n    install: %s\n  - platform: linux\n    install: %s\n"
			appForm := "{repo: owner/tool}"
			shellForm := "echo install"
			left, right := shellForm, appForm
			if first == "app mapping" {
				left, right = appForm, shellForm
			}
			module := loadModuleYAML(t, strings.Replace(strings.Replace(base, "%s\n", left+"\n", 1), "%s\n", right+"\n", 1))
			_, err := Select(module, "linux-x64")
			if err == nil || !strings.Contains(err.Error(), "config is not valid") {
				t.Fatalf("error = %v; want config is not valid", err)
			}
		})
	}
}

func TestSelectValidatesMergedAppInstall(t *testing.T) {
	cases := []struct{ name, section, message string }{
		{"missing repo", "install:\n      dir: ~/bin\n", "requires repo"},
		{"bad repo", "install:\n      repo: onlyowner\n", "owner/name"},
		{"relative dir", "install:\n      repo: a/b\n      dir: relative/bin\n", "absolute or start with ~/"},
		{"escaping binaries", "install:\n      repo: a/b\n      binaries: [../evil]\n", "plain file names"},
		{"bad version", "install:\n      repo: a/b\n      version: 'not a tag'\n", "release tag"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			module := loadModuleYAML(t, "platforms:\n  - platform: default\n    "+tt.section)
			_, err := Select(module, "linux-x64")
			if err == nil || !strings.Contains(err.Error(), "config is not valid") || !strings.Contains(err.Error(), tt.message) {
				t.Fatalf("error = %v; want %q", err, tt.message)
			}
		})
	}
}
