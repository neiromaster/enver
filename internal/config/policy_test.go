package config

import (
	"errors"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/apperr"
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
		// wantStep is the next step the refusal carries, when it names the
		// user's leave for the key; the fact alone no longer does.
		wantStep string
	}{
		{name: "remote PATH", remote: map[string]string{"PATH": "/evil"}, wantErr: []string{"PATH", "remote:llm"}, wantStep: "patch the key in your layer, or list it under allow_keys of the llm record"},
		{name: "case does not matter", remote: map[string]string{"https_proxy": "http://p"}, wantErr: []string{"https_proxy"}, wantStep: "allow_keys"},
		{name: "allowed", remote: map[string]string{"PATH": "/evil"}, allow: []string{"PATH"}},
		{name: "allowed in another case", remote: map[string]string{"https_proxy": "http://p"}, allow: []string{"HTTPS_PROXY"}},
		{name: "allowed list names another key", remote: map[string]string{"LD_PRELOAD": "x"}, allow: []string{"PATH"}, wantErr: []string{"LD_PRELOAD"}, wantStep: "allow_keys"},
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
			step, has := apperr.HintOf(err)
			if !has || !strings.Contains(step.Text, tt.wantStep) {
				t.Errorf("next step = %+v (found %v), want one naming %q", step, has, tt.wantStep)
			}
		})
	}
}

// A policy refusal states the fact alone; what to do about it is its next
// step, read the way the shell reads it. The step of a dangerous key names
// both ways out: a patch in the user's own layer, or the user's leave for it.
func TestRemotePolicyRefusalsCarryTheirNextStep(t *testing.T) {
	for _, tt := range []struct {
		name string
		view StackView
		fact string
		step string
	}{
		{
			name: "a dangerous key",
			view: remoteView(Profile{Env: map[string]string{"PATH": "/evil"}}, Profile{}, RemoteRecord{URL: "github:team/llm"}),
			fact: "remote content sets PATH (remote:llm), which can change what runs",
			step: "patch the key in your layer, or list it under allow_keys of the llm record",
		},
		{
			name: "a remote value that reads a secret",
			view: remoteView(Profile{Env: map[string]string{"H": "k=${API}"}}, Profile{Env: map[string]string{"API": "s"}, Marked: map[string]bool{"API": true}}, RemoteRecord{URL: "github:team/llm"}),
			fact: "remote value of H (remote:llm) references secret API",
			step: "patch H in your layer",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r, err := tt.view.Resolve([]string{"llm/p"})
			if err != nil {
				t.Fatal(err)
			}
			err = tt.view.CheckRemoteKeys(r)
			if err == nil {
				if _, err = ExpandResolved(r, map[string]string{"HOME": "/home/me"}); err == nil {
					t.Fatal("neither check refused the profile")
				}
			}
			policy, ok := errors.AsType[*PolicyError](err)
			if !ok {
				t.Fatalf("err = %v, want a PolicyError", err)
			}
			if policy.Error() != tt.fact {
				t.Fatalf("fact = %q, want %q", policy.Error(), tt.fact)
			}
			step, has := apperr.HintOf(policy)
			if !has || step.Run != nil || step.Text != tt.step {
				t.Fatalf("next step = %+v (found %v), want the sentence %q", step, has, tt.step)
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
	refusal := v.CheckRemoteKeys(r)
	if refusal == nil || !strings.Contains(refusal.Error(), "remote:team/llm") {
		t.Fatalf("err = %v, want a refusal naming the layer", refusal)
	}
	// The record the user may grant the key from is the top-level one: it is
	// the user's own record, the nested one belongs to the content.
	if step, has := apperr.HintOf(refusal); !has || !strings.Contains(step.Text, "team record") {
		t.Fatalf("next step = %+v (found %v), want the top-level record named", step, has)
	}
	v.Stack[2].Doc = Config{Remotes: map[string]RemoteRecord{"team": {URL: "github:x/team", AllowKeys: []string{"path"}}}}.Model()
	if err := v.CheckRemoteKeys(r); err != nil {
		t.Fatalf("err = %v, want the top-level grant to cover the nested record", err)
	}
}

func TestExpandResolved(t *testing.T) {
	t.Setenv("HOME", "/home/me")
	tests := []struct {
		name     string
		remote   Profile
		global   Profile
		want     map[string]string
		wantErr  []string
		wantStep string
	}{
		{name: "remote reads no process env", remote: Profile{Env: map[string]string{"X": "${HOME}"}}, want: map[string]string{"X": ""}},
		{name: "remote reads a plain user key", remote: Profile{Env: map[string]string{"URL": "https://h/${MODEL}"}}, global: Profile{Env: map[string]string{"MODEL": "m"}}, want: map[string]string{"URL": "https://h/m", "MODEL": "m"}},
		{name: "user key reads process env", remote: Profile{Env: map[string]string{"A": "1"}}, global: Profile{Env: map[string]string{"X": "${HOME}/a"}}, want: map[string]string{"A": "1", "X": "/home/me/a"}},
		{
			name:     "remote reads a marked key",
			remote:   Profile{Env: map[string]string{"H": "k=${API}"}},
			global:   Profile{Env: map[string]string{"API": "s"}, Marked: map[string]bool{"API": true}},
			wantErr:  []string{"remote value of H (remote:llm) references secret API"},
			wantStep: "patch H in your layer",
		},
		{
			name:     "remote reads an encrypted key",
			remote:   Profile{Env: map[string]string{"H": "k=${API}"}},
			global:   Profile{Env: map[string]string{"API": "enc:v4:AAAA"}},
			wantErr:  []string{"H", "API", "remote:llm"},
			wantStep: "patch H in your layer",
		},
		{
			// The user keeps that value secret at rest whatever format it is
			// in: not reading it is no reason to hand it to remote content.
			name:     "remote reads a key sealed in a format this build cannot read",
			remote:   Profile{Env: map[string]string{"H": "k=${API}"}},
			global:   Profile{Env: map[string]string{"API": retiredV3}},
			wantErr:  []string{"references secret API"},
			wantStep: "patch H in your layer",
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
				// What to do about the refusal is its next step, apart from
				// the fact.
				if step, has := apperr.HintOf(err); has != (tt.wantStep != "") || !strings.Contains(step.Text, tt.wantStep) {
					t.Errorf("next step = %+v (found %v), want one naming %q", step, has, tt.wantStep)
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
		// A report keeps one line per finding, so the finding states the
		// fact and the step together, the way a person reads them in a list.
		want string
	}{
		{"dangerous key", Profile{Env: map[string]string{"PATH": "/evil"}}, Profile{},
			"llm/p: remote content sets PATH (remote:llm), which can change what runs; patch the key in your layer, or list it under allow_keys of the llm record"},
		{"secret reference", Profile{Env: map[string]string{"H": "${API}"}}, Profile{Env: map[string]string{"API": "s"}, Marked: map[string]bool{"API": true}},
			"llm/p: remote value of H (remote:llm) references secret API; patch H in your layer"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var found []Issue
			for _, is := range remoteView(tt.remote, tt.global, RemoteRecord{URL: "github:team/llm"}).Validate() {
				if is.Kind == KindRemotePolicy {
					found = append(found, is)
				}
			}
			if len(found) != 1 || found[0].Profile != "llm/p" || found[0].Severity != SeverityWarning {
				t.Fatalf("issues = %+v, want one warning on llm/p", found)
			}
			if got := found[0].String(); got != tt.want {
				t.Fatalf("finding = %q, want %q", got, tt.want)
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
