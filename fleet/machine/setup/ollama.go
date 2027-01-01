package setup

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/MemQL/OS/fleet/machine/contract"
	"github.com/MemQL/OS/fleet/machine/host"
)

// Ollama runs the models. The person's own is used while it runs, if it is recent
// enough, and is never started: only they know how. Its app ends every other one that
// has taken its place, and on Linux it is a service of the system, with models of its
// own. Otherwise MemQL Cockpit has a copy: the maker's files of one version, held
// against their sums, in a folder that goes when MemQL Cockpit goes. The copy has an
// address and a name of its own, so that the two never get in each other's way.
type Ollama struct {
	Folder string // of the copy, its models and all that it writes
	Theirs Server // where the person's own answers
	OS     string // as contract has it
	ARM    bool
	AMD    bool // the graphics card is AMD's

	files  fetcher
	from   string    // the address that the files are at
	list   []archive // the files, for tests
	shop   string    // where Ollama gets models, for tests
	kept   string    // where an Ollama that the person starts keeps its models
	free   func(folder string) (uint64, error)
	system func(ctx context.Context, env []string, program string, args ...string) (string, error)
}

const (
	ollamaVersion = "0.40.26"
	// The oldest that runs every one of our models.
	oldestOllama = "0.40.0"
	ollamaFiles  = "https://github.com/ollama/ollama/releases/download/v" + ollamaVersion + "/"
)

// NewOllama is the Ollama of this machine. theirs is where the person's own would
// answer, as in http://127.0.0.1:11434.
func NewOllama(system string, arm, amd bool, home, folder, theirs string) Ollama {
	return Ollama{Folder: filepath.Join(folder, "ollama"), Theirs: Server(theirs), OS: system, ARM: arm, AMD: amd, files: aFetcher(), from: ollamaFiles,
		kept: host.ModelFolder(home), free: host.Room, system: runProgram}
}

// registry is where Ollama gets models.
func (o Ollama) registry() string { return cmp.Or(o.shop, "https://registry.ollama.ai/v2/") }

// archive is a file of Ollama's, with the room that it takes once it is unpacked.
type archive struct {
	name, sum      string
	size, unpacked int64
}

var archives = map[string][]archive{
	"mac":         {{"ollama-darwin.tgz", "9398294c675959cbe0e01aa87682dc01efd36a38d307eaa7ce1ba4bae040ab3c", 199_100_000, 650_000_000}},
	"linux":       {{"ollama-linux-amd64.tar.zst", "af4d3fd9162092b20626fcf1c28903d45fffe4b32a58a10343121467122a802d", 1_757_300_000, 3_000_000_000}},
	"linux-arm":   {{"ollama-linux-arm64.tar.zst", "9be76f2e6c315b9d60b4a4bdcf6620e91bb742ab238f0daffb71a4c8e110aaaa", 1_822_700_000, 3_000_000_000}},
	"linux-amd":   {{"ollama-linux-amd64-rocm.tar.zst", "989e254f25f70c16662db7b0119b919900c4b1a693c8bc83de38e0fcf935ea30", 1_089_400_000, 8_000_000_000}},
	"windows":     {{"ollama-windows-amd64.zip", "29af00634c3e9122d0c48bc4973b96b5a1fd62ce359b0a25043c36c522bfc891", 1_812_000_000, 3_000_000_000}},
	"windows-amd": {{"ollama-windows-amd64-rocm.zip", "8a02edbdb748f02c37d19e489bc9d2f014ef67a8461f40952a4076be0599ade6", 344_500_000, 3_000_000_000}},
}

// needs are the files for this machine. An AMD card takes a second one.
func (o Ollama) needs() []archive {
	if o.list != nil {
		return o.list
	}
	kind := o.OS
	if o.OS == contract.Linux && o.ARM {
		kind += "-arm"
	}
	list := archives[kind]
	if o.AMD && o.OS != contract.Mac && !o.ARM {
		list = append(list[:len(list):len(list)], archives[kind+"-amd"]...)
	}
	return list
}

// Size is what the copy takes from the internet, and room what it still takes on the
// disk while it is unpacked.
func (o Ollama) Size() (size, room int64) {
	for _, a := range o.needs() {
		size += a.size
		file := filepath.Join(o.Folder, a.name)
		room += max(a.size-sizeOf(file)-sizeOf(file+".part"), 0) + a.unpacked
	}
	return size, room
}

// folder is where the copy is: this version of it, or a newer one that the program of
// another connection has fetched.
func (o Ollama) folder() string {
	newest := ollamaVersion
	entries, _ := os.ReadDir(o.Folder)
	for _, entry := range entries {
		if name := entry.Name(); aVersion.FindString(name) == name && atLeast(name, newest) && o.complete(filepath.Join(o.Folder, name)) {
			newest = name
		}
	}
	return filepath.Join(o.Folder, newest)
}

// complete is whether a folder has all that this machine needs of a copy: its program, by a
// name of our own, as the app of Ollama and what updates it end whatever has Ollama's, and
// the part for a graphics card of AMD's, which get writes down there.
func (o Ollama) complete(folder string) bool {
	return isFile(o.in(folder, "memql-ollama")) && (!o.AMD || isFile(filepath.Join(folder, "amd")))
}
func (o Ollama) program() string { return o.in(o.folder(), "memql-ollama") }

// in is where a program is in a folder with Ollama's files.
func (o Ollama) in(folder, name string) string {
	switch o.OS {
	case contract.Linux:
		return filepath.Join(folder, "bin", name)
	case contract.Windows:
		return filepath.Join(folder, name+".exe")
	}
	return filepath.Join(folder, name)
}

// Copied is whether the copy is here, and Mine whether this machine has worked with
// one, whose models are here then.
func (o Ollama) Copied() bool { return o.complete(o.folder()) }
func (o Ollama) Mine() bool {
	_, err := os.Stat(o.models())
	return err == nil || o.Copied()
}
func (o Ollama) models() string { return filepath.Join(o.Folder, "models") }

var aVersion = regexp.MustCompile(`[0-9]+\.[0-9]+\.[0-9]+`)

// recent is whether a version runs our models.
func recent(version string) bool { return atLeast(version, oldestOllama) }

func atLeast(version, oldest string) bool {
	have, need := strings.Split(aVersion.FindString(version), "."), strings.Split(oldest, ".")
	for i := range need {
		if i >= len(have) {
			return false
		}
		a, _ := strconv.Atoi(have[i])
		if b, _ := strconv.Atoi(need[i]); a != b {
			return a > b
		}
	}
	return true
}

// Usable is whether the person's own Ollama runs, and is recent enough.
func (o Ollama) Usable(ctx context.Context) bool { return recent(o.Theirs.Version(ctx)) }

// keeps is the folder that an Ollama has its models in: the copy, or the person's own,
// which says it of a model that it has. Until it has one it goes by who started it: the
// person, or the system, as Ollama's own installer for Linux has it.
func (o Ollama) keeps(ctx context.Context, theirs bool) string {
	if !theirs {
		return o.Folder
	}
	if at := o.Theirs.folder(ctx); at != "" {
		return at
	}
	said, runs := o.service(ctx)
	if !runs {
		return o.kept
	}
	if set := elsewhere.FindStringSubmatch(said); set != nil {
		return set[1]
	}
	if of := itsUser.FindStringSubmatch(said); of != nil {
		if its, err := user.Lookup(of[1]); err == nil {
			return filepath.Join(its.HomeDir, ".ollama", "models")
		}
	}
	return "/"
}

// service is what a Linux says of the service that Ollama's own installer makes there, and
// whether it runs.
func (o Ollama) service(ctx context.Context) (said string, runs bool) {
	if o.OS != contract.Linux {
		return "", false
	}
	said, err := o.system(ctx, nil, "systemctl", "show", "ollama.service", "--property=ActiveState", "--property=User", "--property=Environment")
	return said, err == nil && strings.Contains(said, "ActiveState=active\n")
}

// opens is whether the models run on a graphics card all the same that this person's
// programs may not use. A service has rights of its own.
func (o Ollama) opens(ctx context.Context) bool {
	_, runs := o.service(ctx)
	return runs && !o.Mine() && o.Usable(ctx)
}

var (
	elsewhere = regexp.MustCompile(`(?m)^Environment=.*\bOLLAMA_MODELS=([^"\s]+)`)
	itsUser   = regexp.MustCompile(`(?m)^User=(\S+)$`)
)

func isFile(name string) bool {
	info, err := os.Stat(name)
	return err == nil && info.Mode().IsRegular()
}

// get fetches the copy. done is told how many bytes have arrived.
func (o Ollama) get(ctx context.Context, done func(int64)) error {
	fresh := o.folder() + ".new"
	if err := errors.Join(os.RemoveAll(fresh), os.MkdirAll(fresh, 0700)); err != nil {
		return err
	}
	var before int64
	var parts []string
	for _, a := range o.needs() {
		to := filepath.Join(o.Folder, a.name)
		if err := o.files.fetch(ctx, file{url: o.from + a.name, sum: a.sum, size: a.size}, to, func(n int64) { done(before + n) }); err != nil {
			return err
		}
		before += a.size
		parts = append(parts, to)
	}
	done(whole)
	for _, part := range parts {
		if err := unpack(ctx, part, part, fresh); err != nil {
			_ = os.RemoveAll(fresh)
			if noSpace(err) {
				return ErrDisk
			}
			return fmt.Errorf("unpacking %s: %w", filepath.Base(part), err)
		}
	}
	if o.AMD {
		if err := os.WriteFile(filepath.Join(fresh, "amd"), nil, 0600); err != nil {
			return err
		}
	}
	if err := errors.Join(moved(ctx, o.in(fresh, "ollama"), o.in(fresh, "memql-ollama")), os.RemoveAll(o.folder()), moved(ctx, fresh, o.folder())); err != nil {
		return err
	}
	// The archives, and the copies of older versions. The models stay.
	old, _ := os.ReadDir(o.Folder)
	for _, entry := range old {
		if name := entry.Name(); name != ollamaVersion && (strings.HasPrefix(name, "ollama-") || aVersion.MatchString(name)) {
			_ = os.RemoveAll(filepath.Join(o.Folder, name))
		}
	}
	return nil
}

// moved renames a file or a folder. On Windows whatever checks new programs may hold
// one of them for a moment.
func moved(ctx context.Context, from, to string) (err error) {
	for range 40 {
		if err = os.Rename(from, to); err == nil || !wait(ctx, 250*time.Millisecond) {
			return err
		}
	}
	return err
}

// address is one of this machine where nothing answers.
func address() (Server, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	return Server("http://" + l.Addr().String()), l.Close()
}

// serve runs the copy at an address until ctx ends, or it does by itself. Then the
// error has its last words. When Ollama starts, it throws away what has been downloaded
// of a model an hour ago or more, unless the download is to go on.
func (o Ollama) serve(ctx context.Context, at Server, goesOn bool) error {
	home := filepath.Join(o.Folder, "home")
	if err := errors.Join(os.MkdirAll(home, 0700), os.MkdirAll(o.models(), 0700)); err != nil {
		return err
	}
	o.mend()
	program := o.program()
	cmd := exec.Command(program, "serve")
	// All that it writes is in its folder, and goes with it. It only runs models that
	// are on this machine.
	cmd.Env = append(os.Environ(), "OLLAMA_HOST="+strings.TrimPrefix(string(at), "http://"), "HOME="+home, "USERPROFILE="+home, "OLLAMA_MODELS="+o.models(),
		"OLLAMA_NO_CLOUD=1", "OLLAMA_NOPRUNE="+strconv.FormatBool(goesOn))
	cmd.Dir = filepath.Dir(program)
	last := &tail{}
	cmd.Stdout, cmd.Stderr = last, last
	tether(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	release := hold(cmd.Process)
	defer release()
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	select {
	case err := <-ended:
		return fmt.Errorf("Ollama ended by itself (%v): %s", err, last)
	case <-ctx.Done():
	}
	o.settle()
	stop(cmd.Process)
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		_ = cmd.Process.Kill()
		<-ended
	}
	return ctx.Err()
}

// piece is what Ollama writes down of one piece of a download: which it is, where it
// belongs and how much of it has arrived.
type piece struct{ N, Offset, Size, Completed int64 }

// pieces are what is written down of the downloads that are not done, by the file that
// each belongs to. One that cannot be read has no size.
func (o Ollama) pieces() map[string]map[int64]piece {
	found := map[string]map[int64]piece{}
	files, _ := filepath.Glob(filepath.Join(o.models(), "blobs", "*-partial-*"))
	for _, file := range files {
		at := strings.LastIndexByte(file, '-')
		n, err := strconv.ParseInt(file[at+1:], 10, 64)
		if err != nil {
			continue
		}
		var p piece
		if text, err := os.ReadFile(file); err != nil || json.Unmarshal(text, &p) != nil || p.N != n {
			p = piece{}
		}
		if found[file[:at]] == nil {
			found[file[:at]] = map[int64]piece{}
		}
		found[file[:at]][n] = p
	}
	return found
}

// settle waits until Ollama has written down how far a download is that was just broken
// off. It empties each of those files first, and one that it is stopped over stays empty.
func (o Ollama) settle() {
	before := o.pieces()
	for range 12 {
		if len(before) == 0 {
			return
		}
		time.Sleep(250 * time.Millisecond)
		now := o.pieces()
		if len(broken(now)) == 0 && maps.EqualFunc(before, now, maps.Equal) {
			return
		}
		before = now
	}
}

func broken(all map[string]map[int64]piece) (files []string) {
	for file, pieces := range all {
		for _, p := range pieces {
			if p.Size <= 0 {
				files = append(files, file)
				break
			}
		}
	}
	return files
}

// mend writes down anew what Ollama lost when it was ended over it, as by a power cut.
// It cannot read an empty one, and would never go on with that download. All pieces but
// the last are of one size, so the others say what is missing: only that piece is fetched
// again. Where none says it, the download begins anew. Nothing may be downloading.
func (o Ollama) mend() {
	all := o.pieces()
	for _, file := range broken(all) {
		var size, total int64
		for n, p := range all[file] {
			switch {
			case p.Size <= 0:
			case n > 0:
				size = p.Offset / n
			case len(all[file]) > 1:
				size = p.Size
			}
		}
		if is, err := os.Stat(file); err == nil {
			total = is.Size()
		}
		count := int64(len(all[file]))
		if size <= 0 || total <= (count-1)*size || total > count*size {
			for n := range all[file] {
				_ = os.Remove(fmt.Sprintf("%s-%d", file, n))
			}
			_ = os.Remove(file)
			continue
		}
		for n, p := range all[file] {
			if p.Size > 0 {
				continue
			}
			text, _ := json.Marshal(piece{N: n, Offset: n * size, Size: min(size, total-n*size)})
			_ = os.WriteFile(fmt.Sprintf("%s-%d", file, n), text, 0644)
		}
	}
}

// tail keeps the end of what a program says.
type tail struct {
	mu   sync.Mutex
	text []byte
	cut  bool // there was more
}

func (t *tail) Write(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.text = append(t.text, b...)
	if extra := len(t.text) - 2048; extra > 0 {
		t.text, t.cut = append(t.text[:0], t.text[extra:]...), true
	}
	return len(b), nil
}

// String is that end in whole lines. Ollama says its environment in one when it starts,
// and with it what the person has set there, such as how they sign in at a proxy.
func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	text := string(t.text)
	if _, rest, more := strings.Cut(text, "\n"); t.cut && more {
		text = rest
	}
	lines := slices.DeleteFunc(strings.Split(text, "\n"), func(line string) bool { return strings.Contains(line, `msg="server config"`) })
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// Server is where an Ollama answers on this machine.
type Server string

// onlyHere talks to this machine, whatever proxy the person has set.
var onlyHere = &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}

func (s Server) ask(ctx context.Context, method, path string, data any) (*http.Response, error) {
	body, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, string(s)+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	return onlyHere.Do(req)
}

// patience is how long an Ollama may take to say that it is there. Tests have less.
var patience = 3 * time.Second

// Version is what the Ollama that answers is, or "" when none does.
func (s Server) Version(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	res, err := s.ask(ctx, "GET", "/api/version", nil)
	if err != nil {
		return ""
	}
	defer res.Body.Close()
	var says struct{ Version string }
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&says) != nil {
		return ""
	}
	return says.Version
}

// names are the models that it has.
func (s Server) names(ctx context.Context) (map[string]bool, error) {
	models, err := s.models(ctx)
	if err != nil {
		return nil, err
	}
	names := map[string]bool{}
	for name := range models {
		names[name] = true
	}
	return names, nil
}

// models are those that it has, each with the time that it was fetched at last.
func (s Server) models(ctx context.Context) (map[string]time.Time, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	res, err := s.ask(ctx, "GET", "/api/tags", nil)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var says struct {
		Models []struct {
			Name string
			At   time.Time `json:"modified_at"`
		}
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&says); err != nil || res.StatusCode != 200 {
		return nil, fmt.Errorf("Ollama does not say which models it has: %d %v", res.StatusCode, err)
	}
	models := map[string]time.Time{}
	for _, m := range says.Models {
		models[m.Name] = m.At
	}
	return models, nil
}

// itsFile is the file of a model, as Ollama says it of one.
var itsFile = regexp.MustCompile(`(?m)^FROM (.+)[/\\]blobs[/\\]sha256-`)

// folder is where it has its models, or "" when it has none.
func (s Server) folder(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	have, _ := s.names(ctx)
	for name := range have {
		res, err := s.ask(ctx, "POST", "/api/show", map[string]any{"model": name})
		if err != nil {
			return ""
		}
		var says struct{ Modelfile string }
		_ = json.NewDecoder(io.LimitReader(res.Body, 16<<20)).Decode(&says)
		res.Body.Close()
		if at := itsFile.FindStringSubmatch(says.Modelfile); at != nil && filepath.IsAbs(at[1]) {
			return at[1]
		}
	}
	return ""
}

// drop deletes a model.
func (s Server) drop(ctx context.Context, name string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	res, err := s.ask(ctx, "DELETE", "/api/delete", map[string]any{"model": name})
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 && res.StatusCode != 404 {
		return fmt.Errorf("Ollama answered %d", res.StatusCode)
	}
	return nil
}

// errOld is said by an Ollama that has to be updated before it takes a model.
var errOld = errors.New("this Ollama is too old for the model")

// pull has it fetch a model. It goes on where it stopped, by itself.
func (s Server) pull(ctx context.Context, name string, done func(int64)) error {
	// It says something every few moments, but not while it checks a large file.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	silence := 5 * time.Minute
	idle := time.AfterFunc(silence, cancel)
	defer idle.Stop()
	res, err := s.ask(ctx, "POST", "/api/pull", map[string]any{"model": name})
	if err != nil {
		return err
	}
	defer res.Body.Close()
	parts := map[string]int64{}
	lines := bufio.NewScanner(res.Body)
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		idle.Reset(silence)
		var says struct {
			Status, Digest, Error string
			Completed             int64
		}
		if json.Unmarshal(lines.Bytes(), &says) != nil {
			return errors.New("Ollama says something else than expected")
		}
		switch {
		case strings.Contains(says.Error, "newer version of Ollama"):
			return errOld
		case strings.Contains(says.Error, "no space left"), strings.Contains(says.Error, "not enough space"):
			return ErrDisk
		case line.MatchString(says.Error):
			return fmt.Errorf("%w: %s", ErrOffline, says.Error)
		case says.Error != "":
			return errors.New(says.Error)
		case says.Status == "success":
			return nil
		case says.Digest != "":
			parts[says.Digest] = says.Completed
			var all int64
			for _, n := range parts {
				all += n
			}
			done(all)
		case len(parts) > 0:
			silence = time.Hour
			idle.Reset(silence)
			done(whole)
		}
	}
	return errors.Join(errors.New("the download of the model broke off"), lines.Err())
}
