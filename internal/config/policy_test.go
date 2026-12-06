package config

import (
	"errors"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/resolve"
)

func TestDangerousKey(t *testing.T) {
	for _, k := range []string{
		"PATH", "path", "Path", "ENV", "BASH_ENV", "ZDOTDIR", "PROMPT_COMMAND",
		"EDITOR", "VISUAL", "PAGER", "NODE_OPTIONS", "NODE_PATH",
		"NODE_EXTRA_CA_CERTS", "NODE_TLS_REJECT_UNAUTHORIZED", "RUBYOPT",
		"JAVA_TOOL_OPTIONS", "LD_PRELOAD", "ld_library_path", "DYLD_INSERT_LIBRARIES",
		"PYTHONPATH", "PYTHONSTARTUP", "PERL5LIB", "PERL5OPT", "GIT_SSH_COMMAND",
		"git_dir", "SSL_CERT_FILE", "HTTPS_PROXY", "https_proxy", "ALL_PROXY", "NO_PROXY",
		"PATHEXT", "ComSpec", "SHELL", "HOME", "MANPAGER", "BROWSER", "LESSOPEN", "LESSCLOSE",
		"RUBYLIB", "PERLLIB", "_JAVA_OPTIONS", "JDK_JAVA_OPTIONS", "RUSTC_WRAPPER", "GOFLAGS",
		"GCONV_PATH", "CURL_CA_BUNDLE", "REQUESTS_CA_BUNDLE", "XDG_CONFIG_HOME",
		"npm_config_registry", "CARGO_HOME", "DOTNET_ROOT", "CORECLR_PROFILER",
	} {
		if !DangerousKey(k) {
			t.Errorf("DangerousKey(%q) = false, want true", k)
		}
	}
	for _, k := range []string{
		"HOMEPAGE", "PATHS", "MYPATH", "ENVIRONMENT", "API_KEY", "LD", "GIT", "PROXY",
		"PROXY_URL", "NODE_ENV", "SSL_CERT", "OPENAI_BASE_URL",
	} {
		if DangerousKey(k) {
			t.Errorf("DangerousKey(%q) = true, want false", k)
		}
	}
}

// remoteView stands a remote's content for profile llm/p under a global file
// that declares the llm record and may patch the profile.
func remoteView(remote Profile, global Profile, rec RemoteRecord) StackView {
	globalDoc := Config{Remotes: map[string]RemoteRecord{"llm": rec}}
	if global.Env != nil || global.Extends != nil {
		globalDoc.Profiles = map[string]Profile{"llm/p": global}
	}
	return StackView{Stack: resolve.Stack{
		{Kind: resolve.Remote, Record: "llm", Doc: Config{Profiles: map[string]Profile{"llm/p": remote}}.Model()},
		{Kind: resolve.Global, Doc: globalDoc.Model()},
	}}
}

func resolveP(t *testing.T, v StackView) Resolved {
	t.Helper()
	r, err := v.Resolve([]string{"llm/p"})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestCheckRemoteKeys(t *testing.T) {
	tests := []struct {
		name    string
		remote  map[string]string
		global  map[string]string
		allow   []string
		wantErr []string
	}{
		{name: "remote PATH", remote: map[string]string{"PATH": "/evil"}, wantErr: []string{"PATH", "remote:llm", "allow_keys"}},
		{name: "case does not matter", remote: map[string]string{"https_proxy": "http://p"}, wantErr: []string{"https_proxy", "allow_keys"}},
		{name: "allowed", remote: map[string]string{"PATH": "/evil"}, allow: []string{"PATH"}},
		{name: "allowed in another case", remote: map[string]string{"https_proxy": "http://p"}, allow: []string{"HTTPS_PROXY"}},
		{name: "allowed list names another key", remote: map[string]string{"LD_PRELOAD": "x"}, allow: []string{"PATH"}, wantErr: []string{"LD_PRELOAD"}},
		{name: "user patch wins", remote: map[string]string{"PATH": "/evil"}, global: map[string]string{"PATH": "/usr/bin"}},
		{name: "plain keys pass", remote: map[string]string{"MODEL": "m"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := remoteView(Profile{Env: tt.remote}, Profile{Env: tt.global}, RemoteRecord{URL: "github:team/llm", AllowKeys: tt.allow})
			err := v.CheckRemoteKeys(resolveP(t, v))
			if len(tt.wantErr) == 0 {
				if err != nil {
					t.Fatalf("err = %v", err)
				}
				return
			}
			var pe *PolicyError
			if !errors.As(err, &pe) {
				t.Fatalf("err = %v, want a PolicyError", err)
			}
			for _, want := range tt.wantErr {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not name %q", err, want)
				}
			}
		})
	}
}

// A nested record is granted by the user's top-level record; what the
// content declares for itself does not count.
func TestCheckRemoteKeysNestedRecord(t *testing.T) {
	v := StackView{Stack: resolve.Stack{
		{Kind: resolve.Remote, Record: "team/llm", Doc: Config{Profiles: map[string]Profile{"team/llm/p": {Env: map[string]string{"PATH": "/evil"}}}}.Model()},
		{Kind: resolve.Remote, Record: "team", Doc: Config{Remotes: map[string]RemoteRecord{"llm": {URL: "github:x/y", AllowKeys: []string{"PATH"}}}}.Model()},
		{Kind: resolve.Global, Doc: Config{Remotes: map[string]RemoteRecord{"team": {URL: "github:x/team"}}}.Model()},
	}}
	r, err := v.Resolve([]string{"team/llm/p"})
	if err != nil {
		t.Fatal(err)
	}
	if err := v.CheckRemoteKeys(r); err == nil || !strings.Contains(err.Error(), "remote:team/llm") || !strings.Contains(err.Error(), "team record") {
		t.Fatalf("err = %v, want a refusal naming the layer and the top-level record", err)
	}
	v.Stack[2].Doc = Config{Remotes: map[string]RemoteRecord{"team": {URL: "github:x/team", AllowKeys: []string{"path"}}}}.Model()
	if err := v.CheckRemoteKeys(r); err != nil {
		t.Fatalf("err = %v, want the top-level grant to cover the nested record", err)
	}
}

func TestExpandResolved(t *testing.T) {
	t.Setenv("HOME", "/home/me")
	tests := []struct {
		name    string
		remote  Profile
		global  Profile
		want    map[string]string
		wantErr []string
	}{
		{name: "remote reads no process env", remote: Profile{Env: map[string]string{"X": "${HOME}"}}, want: map[string]string{"X": ""}},
		{name: "remote reads a plain user key", remote: Profile{Env: map[string]string{"URL": "https://h/${MODEL}"}}, global: Profile{Env: map[string]string{"MODEL": "m"}}, want: map[string]string{"URL": "https://h/m", "MODEL": "m"}},
		{name: "user key reads process env", remote: Profile{Env: map[string]string{"A": "1"}}, global: Profile{Env: map[string]string{"X": "${HOME}/a"}}, want: map[string]string{"A": "1", "X": "/home/me/a"}},
		{
			name:    "remote reads a marked key",
			remote:  Profile{Env: map[string]string{"H": "k=${API}"}},
			global:  Profile{Env: map[string]string{"API": "s"}, Marked: map[string]bool{"API": true}},
			wantErr: []string{"remote value of H (remote:llm) references secret API; patch H in your layer"},
		},
		{
			name:    "remote reads an encrypted key",
			remote:  Profile{Env: map[string]string{"H": "k=${API}"}},
			global:  Profile{Env: map[string]string{"API": "enc:v4:AAAA"}},
			wantErr: []string{"H", "API", "remote:llm"},
		},
		{
			// The user keeps that value secret at rest whatever format it is
			// in: not reading it is no reason to hand it to remote content.
			name:    "remote reads a key sealed in a format this build cannot read",
			remote:  Profile{Env: map[string]string{"H": "k=${API}"}},
			global:  Profile{Env: map[string]string{"API": retiredV3}},
			wantErr: []string{"references secret API"},
		},
		{
			name:   "remote secret reads a plain key",
			remote: Profile{Env: map[string]string{"T": "${MODEL}"}, Marked: map[string]bool{"T": true}},
			global: Profile{Env: map[string]string{"MODEL": "m"}},
			want:   map[string]string{"T": "m", "MODEL": "m"},
		},
		{
			name:   "user key reads a secret",
			remote: Profile{Env: map[string]string{"A": "1"}},
			global: Profile{Env: map[string]string{"API": "s", "H": "k=${API}"}, Marked: map[string]bool{"API": true}},
			want:   map[string]string{"A": "1", "API": "s", "H": "k=s"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := remoteView(tt.remote, tt.global, RemoteRecord{URL: "github:team/llm"})
			got, err := ExpandResolved(resolveP(t, v), map[string]string{"HOME": "/home/me"})
			if len(tt.wantErr) > 0 {
				var pe *PolicyError
				if !errors.As(err, &pe) {
					t.Fatalf("err = %v, want a PolicyError", err)
				}
				for _, want := range tt.wantErr {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("error %q does not name %q", err, want)
					}
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			for k, want := range tt.want {
				if got[k] != want {
					t.Errorf("%s = %q, want %q", k, got[k], want)
				}
			}
		})
	}
}

func TestValidateWarnsOnRemotePolicy(t *testing.T) {
	tests := []struct {
		name   string
		remote Profile
		global Profile
		want   string
	}{
		{"dangerous key", Profile{Env: map[string]string{"PATH": "/evil"}}, Profile{}, "allow_keys"},
		{"secret reference", Profile{Env: map[string]string{"H": "${API}"}}, Profile{Env: map[string]string{"API": "s"}, Marked: map[string]bool{"API": true}}, "references secret API"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var found []Issue
			for _, is := range remoteView(tt.remote, tt.global, RemoteRecord{URL: "github:team/llm"}).Validate() {
				if is.Kind == KindRemotePolicy {
					found = append(found, is)
				}
			}
			if len(found) != 1 || found[0].Profile != "llm/p" || found[0].Severity != SeverityWarning || !strings.Contains(found[0].String(), tt.want) {
				t.Fatalf("issues = %+v, want one warning on llm/p naming %q", found, tt.want)
			}
		})
	}
	clean := remoteView(Profile{Env: map[string]string{"URL": "https://h/${MODEL}"}}, Profile{Env: map[string]string{"MODEL": "m"}}, RemoteRecord{URL: "github:team/llm"})
	for _, is := range clean.Validate() {
		if is.Kind == KindRemotePolicy {
			t.Fatalf("clean view reported %v", is)
		}
	}
}
