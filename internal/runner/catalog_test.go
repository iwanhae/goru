package runner

import (
	"context"
	"strings"
	"testing"
)

type fakeRunner struct {
	info Info
	runs int
	req  Request
	out  Outcome
}

func (f *fakeRunner) Info() Info {
	return f.info
}

func (f *fakeRunner) Run(ctx context.Context, req Request) Outcome {
	_ = ctx
	f.runs++
	f.req = req
	return f.out
}

func TestCatalogNamesDefaultAndOrder(t *testing.T) {
	bash := &fakeRunner{info: Info{ID: "bash"}}
	sh := &fakeRunner{info: Info{ID: "sh"}}
	powershell := &fakeRunner{info: Info{ID: "powershell"}}

	cat := NewCatalog(bash, sh, powershell)
	names := cat.Names()
	if len(names) != 3 || names[0] != "bash" || names[1] != "sh" || names[2] != "powershell" {
		t.Fatalf("Names() = %v, want [bash sh powershell]", names)
	}
	names[0] = "changed"
	if cat.Names()[0] != "bash" {
		t.Fatal("Names() must return a copy that cannot mutate the catalog")
	}

	first, ok := cat.Default()
	if !ok || first != bash {
		t.Fatalf("Default() = %v, %v, want first runner bash", first, ok)
	}

	reversed := NewCatalog(sh, bash)
	first, ok = reversed.Default()
	if !ok || first != sh {
		t.Fatalf("NewCatalog must preserve the given order, got default %v", first)
	}

	empty := NewCatalog()
	if _, ok := empty.Default(); ok {
		t.Fatal("Default() on an empty catalog must report false")
	}
	if len(empty.Names()) != 0 {
		t.Fatalf("Names() on an empty catalog = %v, want empty", empty.Names())
	}
}

func TestCatalogValidateChoice(t *testing.T) {
	cat := NewCatalog(
		&fakeRunner{info: Info{ID: "bash"}},
		&fakeRunner{info: Info{ID: "sh"}},
		&fakeRunner{info: Info{ID: "powershell"}},
	)

	for _, tc := range []struct {
		choice string
		want   string
	}{
		{choice: "", want: AutoChoice},
		{choice: "   ", want: AutoChoice},
		{choice: "auto", want: AutoChoice},
		{choice: " AUTO ", want: AutoChoice},
		{choice: " bash ", want: "bash"},
		{choice: "SH", want: "sh"},
		{choice: "PowerShell", want: "powershell"},
	} {
		got, err := cat.ValidateChoice(tc.choice)
		if err != nil {
			t.Errorf("ValidateChoice(%q) returned error: %v", tc.choice, err)
			continue
		}
		if got != tc.want {
			t.Errorf("ValidateChoice(%q) = %q, want %q", tc.choice, got, tc.want)
		}
	}

	for _, tc := range []struct {
		name   string
		choice string
		want   []string
	}{
		{name: "unknown", choice: "zsh", want: []string{`unknown shell "zsh"`, "bash, sh, powershell"}},
		{name: "known but absent", choice: "cmd", want: []string{`shell "cmd" is not available`, "available shells: bash, sh, powershell"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := cat.ValidateChoice(tc.choice)
			if err == nil {
				t.Fatalf("ValidateChoice(%q) = %q, want error", tc.choice, got)
			}
			if got != "" {
				t.Errorf("ValidateChoice(%q) returned normalized %q with error", tc.choice, got)
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("ValidateChoice(%q) error = %q, want substring %q", tc.choice, err, want)
				}
			}
		})
	}

	empty := NewCatalog()
	got, err := empty.ValidateChoice("bash")
	if err == nil {
		t.Fatalf("ValidateChoice on empty catalog = %q, want error", got)
	}
	if !strings.Contains(err.Error(), `"bash"`) || !strings.Contains(err.Error(), "none") {
		t.Errorf("empty catalog error = %q, want shell id and none", err)
	}
	if got, err := empty.ValidateChoice(""); err != nil || got != AutoChoice {
		t.Errorf("empty catalog auto choice = %q, %v, want auto, nil", got, err)
	}
}

func TestCatalogResolve(t *testing.T) {
	bash := &fakeRunner{info: Info{ID: "bash"}}
	sh := &fakeRunner{info: Info{ID: "sh"}}
	cat := NewCatalog(bash, sh)

	for _, choice := range []string{"", "   ", "auto", " AUTO "} {
		got, err := cat.Resolve(choice)
		if err != nil {
			t.Fatalf("Resolve(%q) returned error: %v", choice, err)
		}
		if got != bash {
			t.Fatalf("Resolve(%q) = %v, want default bash", choice, got)
		}
	}

	got, err := cat.Resolve(" sh ")
	if err != nil {
		t.Fatalf("Resolve(sh) returned error: %v", err)
	}
	if got != sh {
		t.Fatalf("Resolve(sh) = %v, want sh", got)
	}

	onlyBash := NewCatalog(bash)
	if got, err := onlyBash.Resolve("sh"); err == nil || got != nil {
		t.Fatalf("Resolve(sh) with only bash = %v, %v, must error without fallback", got, err)
	} else if !strings.Contains(err.Error(), `"sh"`) || !strings.Contains(err.Error(), "not available") {
		t.Errorf("explicit unavailable error = %q", err)
	}
	if got, err := onlyBash.Resolve("unknown"); err == nil || got != nil {
		t.Fatalf("Resolve(unknown) = %v, %v, must not fall back to default", got, err)
	} else if !strings.Contains(err.Error(), `unknown shell "unknown"`) {
		t.Errorf("unknown shell error = %q", err)
	}

	empty := NewCatalog()
	for _, choice := range []string{"", "auto"} {
		if got, err := empty.Resolve(choice); err == nil || got != nil {
			t.Fatalf("Resolve(%q) on empty catalog = %v, %v, want no shell available error", choice, got, err)
		} else if !strings.Contains(err.Error(), "no shell available") {
			t.Errorf("empty auto resolve error = %q, want no shell available", err)
		}
	}
	if got, err := empty.Resolve("bash"); err == nil || got != nil {
		t.Fatalf("Resolve(bash) on empty catalog = %v, %v, want error", got, err)
	} else if !strings.Contains(err.Error(), `"bash"`) || !strings.Contains(err.Error(), "none") {
		t.Errorf("empty explicit resolve error = %q", err)
	}
}
