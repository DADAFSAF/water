//go:build integration

package integration

import (
	"bytes"
	"crypto/sha256"
	"debug/buildinfo"
	"debug/elf"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"runtime/debug"
	"testing"
	"time"

	"github.com/DADAFSAF/water/doc/external"
	"github.com/DADAFSAF/water/internal/jsoncheck"
)

var releasePath = flag.String("water.release", "", "absolute path to a trusted packaged Linux waterd")

func prepareWaterd(t *testing.T, binary string) string {
	t.Helper()
	if *releasePath != "" {
		return prepareRelease(t, binary, *releasePath)
	}
	cmd := exec.CommandContext(t.Context(), "go", "build", "-mod=readonly", "-o", binary, "../../cmd/waterd")
	cmd.Env = append(os.Environ(), "GOWORK=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build waterd: %v %s", err, out)
	}

	return ""
}

// Match the exact keys produced by package_release.py. Decoding into a struct
// would also accept case aliases that the packaging script rejects.
type releaseManifest map[string]any

var releaseProject = regexp.MustCompile("^[a-z][a-z0-9-]{0,31}$")
var releaseRevision = regexp.MustCompile("^[0-9a-f]{40}$")
var releaseTimestamp = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d{1,9})?(?:Z|[+-](?:[01]\d|2[0-3]):[0-5]\d)$`)

func decodeManifest(raw []byte) (releaseManifest, bool) {
	var m releaseManifest
	if !jsoncheck.Decode(raw, &m, jsoncheck.NonNull) {
		return nil, false
	}
	stamp, _ := m["built_at"].(string)
	built, err := time.Parse(time.RFC3339Nano, stamp)
	return m, err == nil && built.Year() > 0 && releaseTimestamp.MatchString(stamp)
}

func releaseArchitecture(info *debug.BuildInfo) string {
	for _, setting := range info.Settings {
		if setting.Key == "GOARCH" {
			return map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[setting.Value]
		}
	}
	return ""
}

func (m releaseManifest) matches(info *debug.BuildInfo, project, digest string) bool {
	settings := map[string]string{}
	for _, s := range info.Settings {
		settings[s.Key] = s.Value
	}
	arch := releaseArchitecture(info)
	if !releaseProject.MatchString(project) || arch == "" || info.Path != "github.com/DADAFSAF/water/cmd/waterd" ||
		settings["CGO_ENABLED"] != "0" || settings["GOOS"] != "linux" ||
		settings["vcs.modified"] != "false" || !releaseRevision.MatchString(settings["vcs.revision"]) {
		return false
	}
	return reflect.DeepEqual(m, releaseManifest{
		"schema_version": "release-manifest/1", "deployment_type": "systemd_binary",
		"project": project, "sha256": digest, "built_at": m["built_at"],
		"sources": map[string]any{"water": settings["vcs.revision"]},
		"target":  map[string]any{"os": "linux", "architecture": arch},
		"runtime": map[string]any{"linkage": "static", "entrypoint": "app", "data_changes": "none"},
	})
}

// Run a private copy so every restart uses exactly the bytes checked here.
func prepareRelease(t *testing.T, binary, path string) string {
	t.Helper()
	data, _, emulator := readRelease(t, path)
	if err := os.WriteFile(binary, data, 0700); err != nil {
		t.Fatal(err)
	}
	return emulator
}

func readRelease(t *testing.T, path string) (data, raw []byte, emulator string) {
	t.Helper()
	if runtime.GOOS != "linux" || !filepath.IsAbs(path) {
		t.Fatal("use an absolute Linux release path on Linux")
	}
	raw, err := os.ReadFile(path + ".json")
	if err != nil {
		t.Fatal(err)
	}
	m, valid := decodeManifest(raw)
	if !valid {
		t.Fatal("invalid release manifest or built_at timestamp")
	}
	data, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	info, err := buildinfo.Read(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	project := os.Getenv("INFRA_RELEASE_PROJECT_ID")
	if project == "" {
		project = "water"
	}
	if !m.matches(info, project, fmt.Sprintf("%x", sha256.Sum256(data))) {
		t.Fatal("release manifest mismatch")
	}
	arch := releaseArchitecture(info)
	file, err := elf.NewFile(bytes.NewReader(data))
	if err != nil || !staticRelease(file, arch) {
		t.Fatal("release ELF architecture or static linkage mismatch")
	}
	if runtime.GOARCH == "amd64" && arch == "aarch64" {
		emulator, err = exec.LookPath("qemu-aarch64")
		if err != nil {
			t.Fatal(err)
		}
	}
	return data, raw, emulator
}

// Verify the executable itself before starting PG. Go build settings alone
// cannot establish the CPU or whether the loader needs shared libraries.
func staticRelease(file *elf.File, arch string) bool {
	cpu, ok := map[string]elf.Machine{"x86_64": elf.EM_X86_64, "aarch64": elf.EM_AARCH64}[arch]
	if !ok || file.Machine != cpu || file.Class != elf.ELFCLASS64 || file.Data != elf.ELFDATA2LSB ||
		(file.Type != elf.ET_EXEC && file.Type != elf.ET_DYN) {
		return false
	}
	executable := false
	for _, prog := range file.Progs {
		if prog.Type == elf.PT_INTERP || prog.Type == elf.PT_DYNAMIC {
			return false
		}
		if prog.Type == elf.PT_LOAD && prog.Flags&elf.PF_X != 0 {
			executable = true
		}
	}
	return executable
}

func TestStaticRelease(t *testing.T) {
	code := &elf.Prog{ProgHeader: elf.ProgHeader{Type: elf.PT_LOAD, Flags: elf.PF_X}}
	file := &elf.File{FileHeader: elf.FileHeader{Machine: elf.EM_X86_64, Class: elf.ELFCLASS64,
		Data: elf.ELFDATA2LSB, Type: elf.ET_EXEC}, Progs: []*elf.Prog{code}}
	if !staticRelease(file, "x86_64") || staticRelease(file, "aarch64") {
		t.Fatal("ELF CPU mismatch")
	}
	for _, kind := range []elf.ProgType{elf.PT_INTERP, elf.PT_DYNAMIC} {
		file.Progs = []*elf.Prog{code, {ProgHeader: elf.ProgHeader{Type: kind}}}
		if staticRelease(file, "x86_64") {
			t.Errorf("accepted %s", kind)
		}
	}
	file.Progs = nil
	if staticRelease(file, "x86_64") {
		t.Fatal("accepted missing executable segment")
	}
}

func (s listingServer) checkReleaseContract(t *testing.T) {
	t.Helper()
	resp, err := s.client.Get(s.base + "/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	defer closeListingResponse(t, resp.Body)
	want := external.Contract()
	body, err := io.ReadAll(io.LimitReader(resp.Body, int64(len(want))+1))
	if err != nil || resp.StatusCode != http.StatusOK || string(body) != want {
		t.Fatalf("release contract differs: status=%d read=%v", resp.StatusCode, err)
	}
}

func TestReleaseManifestDecoding(t *testing.T) {
	for _, raw := range []string{
		`{}`,
		`{"built_at":"2026-02-30T00:00:00Z"}`,
		`{"built_at":"2026-01-01T00:00:00"}`,
		`{"built_at":"2026-01-01T00:00:00+24:00"}`,
		`{"built_at":"2026-01-01T00:00:00+00:60"}`,
		`{"built_at":"2026-01-01T00:00:00Z","project":"wrong","project":"water"}`,
		`{"built_at":"2026-01-01T00:00:00Z","runtime":{"lin\u006bage":"wrong","linkage":"static"}}`,
		`{"built_at":"2026-01-01T00:00:00Z"} {}`,
	} {
		if _, ok := decodeManifest([]byte(raw)); ok {
			t.Errorf("accepted invalid manifest %s", raw)
		}
	}
}

func TestReleaseManifestMatchesBuild(t *testing.T) {
	m, ok := decodeManifest([]byte(`{
        "schema_version":"release-manifest/1", "deployment_type":"systemd_binary",
        "project":"water", "sha256":"digest", "built_at":"2026-01-01T00:00:00.123456+00:00",
        "sources":{"water":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}, "target":{"os":"linux","architecture":"aarch64"},
        "runtime":{"linkage":"static","entrypoint":"app","data_changes":"none"}
    }`))
	if !ok {
		t.Fatal("expected valid release manifest")
	}
	info := debug.BuildInfo{Path: "github.com/DADAFSAF/water/cmd/waterd", Settings: []debug.BuildSetting{
		{Key: "GOOS", Value: "linux"}, {Key: "GOARCH", Value: "arm64"}, {Key: "CGO_ENABLED", Value: "0"},
		{Key: "vcs.modified", Value: "false"}, {Key: "vcs.revision", Value: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
	}}
	if !m.matches(&info, "water", "digest") || m.matches(&info, "other", "digest") || m.matches(&info, "water", "changed") {
		t.Fatal("project or digest check")
	}
	for i, setting := range info.Settings {
		info.Settings[i].Value = ""
		if m.matches(&info, "water", "digest") {
			t.Errorf("accepted missing %s", setting.Key)
		}
		info.Settings[i] = setting
	}
	m["Project"] = "water"
	if m.matches(&info, "water", "digest") {
		t.Fatal("accepted case alias")
	}
	delete(m, "Project")
	m["target"] = map[string]any{"os": "linux", "architecture": "x86_64"}
	if m.matches(&info, "water", "digest") {
		t.Error("accepted wrong architecture")
	}
	m["target"] = map[string]any{"os": "linux", "architecture": "aarch64"}
	m["sources"] = map[string]any{"water": "other"}
	if m.matches(&info, "water", "digest") {
		t.Error("accepted wrong revision")
	}
	info.Settings[4].Value = "other"
	if m.matches(&info, "water", "digest") {
		t.Error("accepted malformed revision in both build and manifest")
	}
}

func (f waterdFixture) command(t *testing.T) *exec.Cmd {
	if f.emulator != "" {
		return exec.CommandContext(t.Context(), f.emulator, f.binary)
	}
	return exec.CommandContext(t.Context(), f.binary)
}
