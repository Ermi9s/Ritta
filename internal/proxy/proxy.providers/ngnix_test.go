package proxyproviders

import (
	"errors"
	"strings"
	"testing"
	"os"
	"path/filepath"

	"ritta/internal/config"
	"ritta/internal/logger"
)

func testLogger() *logger.Logger {
	return logger.New(100)
}

type fakeSSHRunner struct {
	sudoCalls       []string
	sudoStdinCalls  []string
	sudoStdinInputs []string
	results         []error
}

func (f *fakeSSHRunner) next() error {
	idx := len(f.sudoCalls) + len(f.sudoStdinCalls) - 1
	if idx >= 0 && idx < len(f.results) {
		return f.results[idx]
	}
	return nil
}

func (f *fakeSSHRunner) RunSudo(command string) error {
	f.sudoCalls = append(f.sudoCalls, command)
	return f.next()
}

func (f *fakeSSHRunner) RunSudoWithStdin(command, stdin string) error {
	f.sudoStdinCalls = append(f.sudoStdinCalls, command)
	f.sudoStdinInputs = append(f.sudoStdinInputs, stdin)
	return f.next()
}

func TestGenerateConfig(t *testing.T) {
	domain := config.Domain{Host: "something.com", Port: 8080}
	conf := GenerateConfig(domain)

	checks := []string{
		"listen 80;",
		"listen [::]:80;",
		"server_name something.com;",
		"proxy_pass http://127.0.0.1:8080;",
		"proxy_set_header Host $host;",
		"proxy_set_header X-Real-IP $remote_addr;",
		"proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;",
		"proxy_set_header X-Forwarded-Proto $scheme;",
	}
	for _, want := range checks {
		if !strings.Contains(conf, want) {
			t.Errorf("GenerateConfig() missing %q in:\n%s", want, conf)
		}
	}
}

func TestNginx_EnsureInstalled(t *testing.T) {
	t.Run("nginx present", func(t *testing.T) {
		runner := &fakeSSHRunner{}
		n := NewNginx(runner, testLogger())
		if err := n.EnsureInstalled(); err != nil {
			t.Errorf("EnsureInstalled() = %v, want nil", err)
		}
	})

	t.Run("nginx missing", func(t *testing.T) {
		runner := &fakeSSHRunner{results: []error{errors.New("not found")}}
		n := NewNginx(runner, testLogger())
		if err := n.EnsureInstalled(); err == nil {
			t.Error("EnsureInstalled() = nil, want an error")
		}
	})
}

func TestNginx_ConfigureDomain(t *testing.T) {
	runner := &fakeSSHRunner{}
	n := NewNginx(runner, testLogger())
	domain := config.Domain{Host: "something.com", Port: 3000}

	if err := n.ConfigureDomain(domain); err != nil {
		t.Fatalf("ConfigureDomain() = %v, want nil", err)
	}

	if len(runner.sudoStdinCalls) != 1 {
		t.Fatalf("expected 1 RunSudoWithStdin call, got %d", len(runner.sudoStdinCalls))
	}
	if !strings.Contains(runner.sudoStdinCalls[0], "/etc/nginx/conf.d/ritta-something.com.conf") {
		t.Errorf("expected write to ritta-something.com.conf, got command: %q", runner.sudoStdinCalls[0])
	}
	if !strings.Contains(runner.sudoStdinInputs[0], "server_name something.com;") {
		t.Errorf("expected config content to target something.com, got:\n%s", runner.sudoStdinInputs[0])
	}

	t.Run("write failure propagates", func(t *testing.T) {
		runner := &fakeSSHRunner{results: []error{errors.New("permission denied")}}
		n := NewNginx(runner, testLogger())
		if err := n.ConfigureDomain(domain); err == nil {
			t.Error("ConfigureDomain() = nil, want an error")
		}
	})
}

func TestNginx_Test(t *testing.T) {
	t.Run("passes", func(t *testing.T) {
		runner := &fakeSSHRunner{}
		n := NewNginx(runner, testLogger())
		if err := n.Test(); err != nil {
			t.Errorf("Test() = %v, want nil", err)
		}
		if len(runner.sudoCalls) != 1 || runner.sudoCalls[0] != "nginx -t" {
			t.Errorf("expected a single 'nginx -t' call, got %v", runner.sudoCalls)
		}
	})

	t.Run("fails", func(t *testing.T) {
		runner := &fakeSSHRunner{results: []error{errors.New("syntax error")}}
		n := NewNginx(runner, testLogger())
		if err := n.Test(); err == nil {
			t.Error("Test() = nil, want an error")
		}
	})
}

func TestNginx_Reload(t *testing.T) {
	t.Run("enables then reloads", func(t *testing.T) {
		runner := &fakeSSHRunner{}
		n := NewNginx(runner, testLogger())
		if err := n.Reload(); err != nil {
			t.Fatalf("Reload() = %v, want nil", err)
		}
		want := []string{"systemctl enable --now nginx", "systemctl reload nginx"}
		if len(runner.sudoCalls) != len(want) {
			t.Fatalf("expected calls %v, got %v", want, runner.sudoCalls)
		}
		for i, w := range want {
			if runner.sudoCalls[i] != w {
				t.Errorf("call %d = %q, want %q", i, runner.sudoCalls[i], w)
			}
		}
	})

	t.Run("stops if enable fails", func(t *testing.T) {
		runner := &fakeSSHRunner{results: []error{errors.New("enable failed")}}
		n := NewNginx(runner, testLogger())
		if err := n.Reload(); err == nil {
			t.Fatal("Reload() = nil, want an error")
		}
		if len(runner.sudoCalls) != 1 {
			t.Errorf("expected Reload to stop after enable failure, got calls: %v", runner.sudoCalls)
		}
	})
}

func TestNginx_Configure(t *testing.T) {
	t.Run("no domains is a no-op success", func(t *testing.T) {
		runner := &fakeSSHRunner{}
		n := NewNginx(runner, testLogger())
		if err := n.Configure(nil); err != nil {
			t.Errorf("Configure(nil) = %v, want nil", err)
		}
		if len(runner.sudoCalls) != 0 || len(runner.sudoStdinCalls) != 0 {
			t.Errorf("expected no SSH calls for empty domain list, got sudo=%v stdin=%v", runner.sudoCalls, runner.sudoStdinCalls)
		}
	})

	t.Run("full happy path runs install, configure, test, reload in order", func(t *testing.T) {
		runner := &fakeSSHRunner{}
		n := NewNginx(runner, testLogger())
		domains := []config.Domain{
			{Host: "a.something.com", Port: 3000},
			{Host: "b.something.com", Port: 3001},
		}

		if err := n.Configure(domains); err != nil {
			t.Fatalf("Configure() = %v, want nil", err)
		}

		if len(runner.sudoStdinCalls) != 2 {
			t.Errorf("expected a config write per domain, got %d", len(runner.sudoStdinCalls))
		}

		wantSudo := []string{
			"command -v nginx >/dev/null 2>&1 || [ -x /usr/sbin/nginx ]",
			"nginx -t",
			"systemctl enable --now nginx",
			"systemctl reload nginx",
		}
		if len(runner.sudoCalls) != len(wantSudo) {
			t.Fatalf("RunSudo calls = %v, want %v", runner.sudoCalls, wantSudo)
		}
		for i, w := range wantSudo {
			if runner.sudoCalls[i] != w {
				t.Errorf("RunSudo call %d = %q, want %q", i, runner.sudoCalls[i], w)
			}
		}
	})

	t.Run("stops if a domain fails to configure", func(t *testing.T) {
		runner := &fakeSSHRunner{results: []error{nil, errors.New("disk full")}}
		n := NewNginx(runner, testLogger())
		domains := []config.Domain{{Host: "a.something.com", Port: 3000}}

		if err := n.Configure(domains); err == nil {
			t.Fatal("Configure() = nil, want an error")
		}
		if len(runner.sudoCalls) != 1 {
			t.Errorf("expected Configure to stop after the failed domain (no Test/Reload), got sudo calls: %v", runner.sudoCalls)
		}
	})
}

func TestNginx_SyncNginx_ArchivesLegacyConfigsAndUploads(t *testing.T) {
	runner := &fakeSSHRunner{}
	n := NewNginx(runner, testLogger())

	tmpDir := t.TempDir()
	deployDir := filepath.Join(tmpDir, "deploy")
	confD := filepath.Join(deployDir, "nginx", "conf.d")
	sitesAvail := filepath.Join(deployDir, "nginx", "sites-available")
	os.MkdirAll(confD, 0755)
	os.MkdirAll(sitesAvail, 0755)

	os.WriteFile(filepath.Join(confD, "global.conf"), []byte("server_tokens off;"), 0644)
	os.WriteFile(filepath.Join(sitesAvail, "app.example.com.conf"), []byte("server {}"), 0644)

	err := n.SyncNginx(deployDir, []config.Domain{{Host: "app.example.com", Port: 3000}}, "all")
	if err != nil {
		t.Fatalf("SyncNginx failed: %v", err)
	}

	foundArchive := false
	wildcardArchive := false
	for _, cmd := range runner.sudoCalls {
		if strings.Contains(cmd, "backup-ritta") && strings.Contains(cmd, "ritta-app.example.com.conf") {
			foundArchive = true
		}
		if strings.Contains(cmd, "ritta-*.conf") {
			wildcardArchive = true
		}
	}
	if !foundArchive {
		t.Errorf("expected command archiving legacy ritta config for app.example.com to backup-ritta")
	}
	if wildcardArchive {
		t.Errorf("SyncNginx must not use wildcard ritta-*.conf archival as it breaks other co-hosted projects on the server")
	}

	foundSitesAvailable := false
	for _, cmd := range runner.sudoStdinCalls {
		if strings.Contains(cmd, "/etc/nginx/sites-available/app.example.com.conf") {
			foundSitesAvailable = true
			break
		}
	}
	if !foundSitesAvailable {
		t.Errorf("expected upload to /etc/nginx/sites-available/app.example.com.conf")
	}
}

func TestGenerateConfig_TLS(t *testing.T) {
	domain := config.Domain{Host: "api.example.com", Port: 4000, TLS: true}
	conf := GenerateConfig(domain)

	checks := []string{
		"listen 80;",
		"listen 443 ssl;",
		"server_name api.example.com;",
		"return 301 https://$host$request_uri;",
		"/etc/letsencrypt/live/api.example.com/fullchain.pem;",
		"/etc/letsencrypt/live/api.example.com/privkey.pem;",
		"limit_req zone=app_general burst=40 nodelay;",
		"proxy_pass http://127.0.0.1:4000;",
	}
	for _, want := range checks {
		if !strings.Contains(conf, want) {
			t.Errorf("GenerateConfig(TLS=true) missing %q in:\n%s", want, conf)
		}
	}
}

func TestGenerateLocalConfigs(t *testing.T) {
	t.Run("errors when domains are empty", func(t *testing.T) {
		deployDir := filepath.Join(t.TempDir(), "deploy")
		if _, err := GenerateLocalConfigs(deployDir, nil, false); err == nil {
			t.Fatal("expected error for empty domains, got nil")
		}
	})

	t.Run("writes domain configs, removes placeholder, respects force", func(t *testing.T) {
		deployDir := filepath.Join(t.TempDir(), "deploy")
		sitesAvail := filepath.Join(deployDir, "nginx", "sites-available")
		if err := os.MkdirAll(sitesAvail, 0755); err != nil {
			t.Fatalf("MkdirAll failed: %v", err)
		}
		placeholder := filepath.Join(sitesAvail, "app.example.com.conf")
		if err := os.WriteFile(placeholder, []byte("placeholder"), 0644); err != nil {
			t.Fatalf("WriteFile placeholder failed: %v", err)
		}

		domains := []config.Domain{
			{Host: "app.myreal.com", Port: 3000, TLS: true, Env: "production"},
			{Host: "app.myreal.com", Port: 3001, TLS: false, Env: "staging"},
		}
		// Use distinct host for staging to test staging filename generation
		domains[1].Host = "beta.myreal.com"

		res, err := GenerateLocalConfigs(deployDir, domains, false)
		if err != nil {
			t.Fatalf("GenerateLocalConfigs failed: %v", err)
		}
		if len(res.Created) != 2 {
			t.Fatalf("expected 2 created files, got %d: %v", len(res.Created), res.Created)
		}
		if len(res.Removed) != 1 || res.Removed[0] != placeholder {
			t.Errorf("expected placeholder %s to be removed, got %v", placeholder, res.Removed)
		}
		if _, err := os.Stat(placeholder); !os.IsNotExist(err) {
			t.Errorf("expected %s to be removed", placeholder)
		}

		prodConf := filepath.Join(sitesAvail, "app.myreal.com.conf")
		stagingConf := filepath.Join(sitesAvail, "beta.myreal.com.staging.conf")
		if _, err := os.Stat(prodConf); err != nil {
			t.Errorf("expected %s to exist: %v", prodConf, err)
		}
		if _, err := os.Stat(stagingConf); err != nil {
			t.Errorf("expected %s to exist: %v", stagingConf, err)
		}

		// Custom edit should be skipped when force=false
		if err := os.WriteFile(prodConf, []byte("# custom"), 0644); err != nil {
			t.Fatalf("WriteFile custom failed: %v", err)
		}
		res2, err := GenerateLocalConfigs(deployDir, domains, false)
		if err != nil {
			t.Fatalf("GenerateLocalConfigs(force=false) failed: %v", err)
		}
		if len(res2.Skipped) != 2 {
			t.Errorf("expected 2 skipped files, got %v", res2.Skipped)
		}
		data, _ := os.ReadFile(prodConf)
		if string(data) != "# custom" {
			t.Errorf("expected custom content to be preserved, got %q", string(data))
		}

		// force=true should overwrite
		res3, err := GenerateLocalConfigs(deployDir, domains, true)
		if err != nil {
			t.Fatalf("GenerateLocalConfigs(force=true) failed: %v", err)
		}
		if len(res3.Created) != 2 {
			t.Errorf("expected 2 created files with force=true, got %v", res3.Created)
		}
		data, _ = os.ReadFile(prodConf)
		if !strings.Contains(string(data), "server_name app.myreal.com;") {
			t.Errorf("expected overwritten config for app.myreal.com, got %q", string(data))
		}
	})
}
