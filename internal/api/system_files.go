package api

import (
	"bufio"
	"cmp"
	"compress/gzip"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/library"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

func (c *Ctx) bodyBytes(max int64) ([]byte, error) {
	return io.ReadAll(http.MaxBytesReader(c.W, c.R.Body, max))
}

// mount ist ein eingehängtes Dateisystem mit der Art, wie .NETs DriveInfo sie nennt.
type mount struct{ dir, typ string }

func mounts() []mount {
	f, err := os.Open("/proc/self/mounts")
	if err != nil {
		return []mount{{"/", "Fixed"}}
	}
	defer f.Close()
	var l []mount
	oct := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	for z := bufio.NewScanner(f); z.Scan(); {
		t := strings.Fields(z.Text())
		if len(t) < 3 {
			continue
		}
		l = append(l, mount{oct.Replace(t[1]), driveType(t[2])})
	}
	return l
}

func driveType(fs string) string {
	switch fs {
	case "tmpfs", "ramfs", "devtmpfs", "devfs", "proc", "sysfs", "devpts", "mqueue", "securityfs", "debugfs", "tracefs", "configfs", "pstore", "bpf", "hugetlbfs",
		"efivarfs", "fusectl", "binfmt_misc", "nsfs", "selinuxfs", "rpc_pipefs", "cgroup", "cgroup2", "cgroup2fs", "cgroupfs":
		return "Ram"
	case "nfs", "nfs4", "cifs", "smb", "smb2", "smb3", "smbfs", "9p", "ceph", "afs", "autofs", "glusterfs", "lustre":
		return "Network"
	case "iso9660", "udf":
		return "CDRom"
	}
	if strings.HasPrefix(fs, "fuse") {
		return "Network"
	}
	return "Fixed"
}

// folderStorage misst den Platz auf dem Datenträger eines Ordners (StorageHelper.GetFreeSpaceOf); -1, wenn er fehlt.
func folderStorage(p string, l []mount) dto.FolderStorageDto {
	r := dto.FolderStorageDto{Path: p, FreeSpace: -1, UsedSpace: -1}
	echt, err := filepath.EvalSymlinks(p)
	if err != nil {
		return r
	}
	best := -1
	for i, m := range l {
		if (echt == m.dir || strings.HasPrefix(echt, strings.TrimSuffix(m.dir, "/")+"/")) && (best < 0 || len(m.dir) >= len(l[best].dir)) {
			best = i
		}
	}
	var st syscall.Statfs_t
	if best < 0 || syscall.Statfs(echt, &st) != nil {
		return r
	}
	r.FreeSpace = int64(st.Bavail) * st.Bsize
	r.UsedSpace = int64(st.Blocks)*st.Bsize - r.FreeSpace
	r.StorageType, r.DeviceId = l[best].typ, l[best].dir
	return r
}

func freeSpace(p string) (int64, error) {
	var st syscall.Statfs_t
	err := syscall.Statfs(p, &st)
	return int64(st.Bavail) * st.Bsize, err
}

func (y *system) storage(c *Ctx) error {
	k, l := y.Config, mounts()
	libs, err := k.Libraries()
	if err != nil {
		return err
	}
	r := dto.SystemStorageDto{
		ProgramDataFolder: folderStorage(k.Program, l), WebFolder: folderStorage(k.Web, l), LogFolder: folderStorage(k.Log, l), CacheFolder: folderStorage(k.Cache(), l),
		ImageCacheFolder: folderStorage(filepath.Join(k.Cache(), "images"), l), InternalMetadataFolder: folderStorage(k.Metadata(), l),
		TranscodingTempFolder: folderStorage(k.Transcodes(), l),
	}
	for _, b := range libs {
		x := dto.LibraryStorageDto{Id: library.ItemID(k, dto.BaseItemKindCollectionFolder, b.Path), Name: b.Name}
		for _, p := range b.Locations {
			x.Folders = append(x.Folders, folderStorage(p, l))
		}
		r.Libraries = append(r.Libraries, x)
	}
	return c.JSON(r)
}

// ── Ordnerauswahl ──

func (y *system) drives(c *Ctx) error {
	r := []dto.FileSystemEntryInfo{}
	for _, m := range mounts() {
		var st syscall.Statfs_t
		if m.typ == "Ram" || m.typ == "CDRom" || syscall.Statfs(m.dir, &st) != nil || st.Blocks == 0 {
			continue
		}
		if i, err := os.Stat(m.dir); err != nil || !i.IsDir() || slices.ContainsFunc(r, func(x dto.FileSystemEntryInfo) bool { return x.Path == m.dir }) {
			continue
		}
		r = append(r, dto.FileSystemEntryInfo{Name: m.dir, Path: m.dir, Type: dto.FileSystemEntryTypeDirectory})
	}
	slices.SortFunc(r, func(a, b dto.FileSystemEntryInfo) int { return strings.Compare(a.Path, b.Path) })
	return c.JSON(r)
}

func (y *system) directory(c *Ctx) error {
	p, dateien, ordner := c.Need("path"), c.BoolOr("includeFiles", false), c.BoolOr("includeDirectories", false)
	p, err := filepath.Abs(p)
	if err != nil {
		return ErrNotFound
	}
	l, err := os.ReadDir(p)
	if errors.Is(err, syscall.ENOTDIR) {
		return ErrNotFound
	}
	if errors.Is(err, fs.ErrPermission) {
		return ErrForbidden
	}
	if err != nil {
		return err
	}
	r := []dto.FileSystemEntryInfo{}
	for _, e := range l {
		x := dto.FileSystemEntryInfo{Name: e.Name(), Path: filepath.Join(p, e.Name()), Type: dto.FileSystemEntryTypeFile}
		dir := e.IsDir()
		if e.Type()&fs.ModeSymlink != 0 {
			st, err := os.Stat(x.Path)
			dir = err == nil && st.IsDir()
		}
		if dir {
			x.Type = dto.FileSystemEntryTypeDirectory
		}
		if dir && ordner || !dir && dateien {
			r = append(r, x)
		}
	}
	slices.SortFunc(r, func(a, b dto.FileSystemEntryInfo) int {
		return cmp.Or(strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), strings.Compare(a.Name, b.Name))
	})
	return c.JSON(r)
}

// parentPath entspricht Path.GetDirectoryName: „/“ hat keinen Oberordner, „/a/“ gehört zu „/a“.
func (y *system) parentPath(c *Ctx) error {
	p := c.Need("path")
	i := strings.LastIndexByte(p, '/')
	switch {
	case strings.Trim(p, "/") == "":
		return c.JSON(nil)
	case i < 0:
		return c.JSON("")
	}
	if p = strings.TrimRight(p[:i], "/"); p == "" {
		p = "/"
	}
	return c.JSON(p)
}

func (y *system) validatePath(c *Ctx) error {
	var d dto.ValidatePathDto
	if err := c.bodyObject(&d); err != nil {
		return err
	}
	st, err := os.Stat(d.Path)
	if err != nil || d.IsFile != nil && *d.IsFile == st.IsDir() {
		return ErrNotFound
	}
	if d.IsFile == nil && d.ValidateWritable {
		f, err := os.CreateTemp(d.Path, ".schreibtest-*")
		if err != nil {
			return &Error{Status: http.StatusForbidden, Text: "Der Ordner ist nicht beschreibbar."}
		}
		f.Close()
		if err := os.Remove(f.Name()); err != nil {
			return err
		}
	}
	return c.NoContent()
}

// ── Protokolle ──

func (y *system) logs(c *Ctx) error {
	l, err := os.ReadDir(y.Config.Log)
	if err != nil {
		y.Log.Error("Protokollordner nicht lesbar", "fehler", err)
	}
	r := []dto.LogFile{}
	for _, e := range l {
		if x := strings.ToLower(filepath.Ext(e.Name())); x != ".txt" && x != ".log" {
			continue
		}
		st, err := os.Stat(filepath.Join(y.Config.Log, e.Name()))
		if err != nil || !st.Mode().IsRegular() {
			continue
		}
		r = append(r, dto.LogFile{Name: e.Name(), Size: st.Size(), DateModified: dto.At(st.ModTime()), DateCreated: dto.At(created(st))})
	}
	slices.SortFunc(r, func(a, b dto.LogFile) int {
		return cmp.Or(b.DateModified.Compare(a.DateModified.Time), b.DateCreated.Compare(a.DateCreated.Time), strings.Compare(a.Name, b.Name))
	})
	return c.JSON(r)
}

// created ist wie bei .NET der frühere der beiden Zeitpunkte, wenn das Dateisystem keine Entstehungszeit nennt.
func created(st fs.FileInfo) time.Time {
	t := st.ModTime()
	if s, ok := st.Sys().(*syscall.Stat_t); ok {
		if x := time.Unix(s.Ctim.Unix()); x.Before(t) {
			t = x
		}
	}
	return t
}

func (y *system) logFile(c *Ctx) error {
	name := c.Need("name")
	l, err := os.ReadDir(y.Config.Log)
	if err != nil {
		y.Log.Error("Protokollordner nicht lesbar", "fehler", err)
	}
	i := slices.IndexFunc(l, func(e fs.DirEntry) bool { return e.Name() == name })
	if i < 0 {
		i = slices.IndexFunc(l, func(e fs.DirEntry) bool { return strings.EqualFold(e.Name(), name) })
	}
	fehlt := &Error{Status: http.StatusNotFound, Text: "Log file not found."}
	if i < 0 {
		return fehlt
	}
	f, err := os.Open(filepath.Join(y.Config.Log, l[i].Name()))
	if err != nil {
		return err
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		return fehlt
	}
	// Ohne Content-Length: Die Datei wächst womöglich gerade.
	h := c.W.Header()
	h.Set("Content-Type", "text/plain; charset=utf-8")
	if c.R.Method == http.MethodHead {
		return nil
	}
	if !gzipAllowed(c.R) {
		_, _ = io.Copy(c.W, f)
		return nil
	}
	h.Set("Content-Encoding", "gzip")
	h.Add("Vary", "Accept-Encoding")
	z := packer.Get().(*gzip.Writer)
	defer packer.Put(z)
	z.Reset(c.W)
	_, _ = io.Copy(z, f)
	_ = z.Close()
	return nil
}

const maxClientLog = 1_000_000

// uploads zählt die Protokolle, die Clients an einem Tag geschickt haben. Sie liegen bis zum Aufräumen auf der Platte.
type uploads struct {
	mu sync.Mutex
	l  []logUpload
}

type logUpload struct {
	at   time.Time
	user string
	size int
}

const (
	maxUserUploads, maxUserUploadBytes = 50, 20_000_000
	maxUploads, maxUploadBytes         = 500, 200_000_000 // aller Benutzer
)

func (u *uploads) take(user string, size int, now time.Time) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.l = slices.DeleteFunc(u.l, func(x logUpload) bool { return now.Sub(x.at) > 24*time.Hour })
	n, bytes, all := 1, size, size
	for _, x := range u.l {
		all += x.size
		if x.user == user {
			n++
			bytes += x.size
		}
	}
	if n > maxUserUploads || bytes > maxUserUploadBytes || len(u.l) >= maxUploads || all > maxUploadBytes {
		return false
	}
	u.l = append(u.l, logUpload{now, user, size})
	return true
}

// clientLog nimmt das Protokoll eines Clients an (ClientLogController).
func (y *system) clientLog(c *Ctx) error {
	if !y.Config.Server().AllowClientLogUpload {
		return ErrForbidden
	}
	zuGross := &Error{Status: http.StatusRequestEntityTooLarge, Text: "Payload must be less than 1,000,000 bytes"}
	if c.R.ContentLength > maxClientLog {
		return zuGross
	}
	b, err := c.bodyBytes(maxClientLog)
	var m *http.MaxBytesError
	if errors.As(err, &m) {
		return zuGross
	}
	if err != nil {
		return err
	}
	user := ""
	if u := c.User(); u != nil {
		user = u.ID.String()
	}
	if !y.uploads.take(user, len(b), time.Now()) {
		return &Error{Status: http.StatusTooManyRequests, Text: "Heute sind schon zu viele Protokolle eingegangen"}
	}
	version := c.Auth.Version
	if c.Auth.IsAPIKey {
		version = "apikey"
	}
	name := "upload_" + leafName(c.Auth.Client, "unknown-client") + "_" + leafName(version, "unknown-version") + "_" + time.Now().UTC().Format("20060102150405") + "_" + dto.NewID().String() + ".log"
	if err := config.WriteFile(filepath.Join(y.Config.Log, name), b); err != nil {
		return err
	}
	return c.JSON(dto.ClientLogDocumentResponseDto{FileName: name})
}

// leafName lässt vom Namen nur übrig, was in einem Dateinamen stehen darf.
func leafName(t, sonst string) string {
	t = t[strings.LastIndexByte(t, '/')+1:]
	t = strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7F {
			return -1
		}
		return r
	}, strings.ToValidUTF8(t, ""))
	if len(t) > 80 {
		t = strings.ToValidUTF8(t[:80], "")
	}
	if t == "" || t == "." || t == ".." {
		return sonst
	}
	return t
}

func (y *system) activity(c *Ctx) error {
	f := store.ActivityQuery{StartIndex: dto.V(c.Int("startIndex")), Limit: dto.V(c.Int("limit")), HasUser: c.Bool("hasUserId"), Name: c.Str("name"), Overview: c.Str("overview"),
		ShortOverview: c.Str("shortOverview"), Type: c.Str("type"), User: c.Str("username"), MinDate: dto.V(c.Time("minDate")), MaxDate: dto.V(c.Time("maxDate")),
		SortBy: Enums[dto.ActivityLogSortBy](c, "sortBy")}
	if id := c.ID("itemId"); !id.IsEmpty() {
		f.ItemID = id.String()
	}
	if c.Str("severity") != "" {
		f.Severity = NeedEnum[dto.LogLevel](c, "severity")
	}
	richtung := Enums[dto.SortOrder](c, "sortOrder")
	for i := range f.SortBy { // fehlende Richtungen übernehmen die erste (RequestHelpers.GetOrderBy)
		if i >= len(richtung) {
			i = 0
		}
		f.Desc = append(f.Desc, len(richtung) > 0 && richtung[i] == dto.SortOrderDescending)
	}
	l, n, err := y.Store.Activity(c.R.Context(), f)
	if err != nil {
		return err
	}
	return c.JSON(dto.ActivityLogEntryQueryResult{Items: l, TotalRecordCount: n, StartIndex: f.StartIndex})
}
