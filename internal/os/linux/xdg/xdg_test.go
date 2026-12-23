//go:build linux && !android && (amd64 || arm64)

package xdg

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/godbus/dbus/v5"

	"ekesti.dev/etch/internal/os/driver"
)

func makeTestPNG(t *testing.T, w, h int, c color.NRGBA) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetNRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func TestEncodeSNIPixmapARGB32(t *testing.T) {
	raw := makeTestPNG(t, 2, 2, color.NRGBA{R: 0x11, G: 0x22, B: 0x33, A: 0x80})
	pm, err := encodeSNIPixmap(raw, false, true)
	if err != nil {
		t.Fatalf("encodeSNIPixmap: %v", err)
	}
	if pm.Width != 2 || pm.Height != 2 || len(pm.Pixels) != 16 {
		t.Fatalf("unexpected pixmap shape: %dx%d len=%d", pm.Width, pm.Height, len(pm.Pixels))
	}
	want := []byte{0x80, 0x11, 0x22, 0x33}
	if !bytes.Equal(pm.Pixels[:4], want) {
		t.Fatalf("first pixel = %x, want ARGB %x", pm.Pixels[:4], want)
	}

	tplDark, err := encodeSNIPixmap(raw, true, true)
	if err != nil {
		t.Fatalf("encodeSNIPixmap template dark: %v", err)
	}
	if wantDark := []byte{0x80, 0xff, 0xff, 0xff}; !bytes.Equal(tplDark.Pixels[:4], wantDark) {
		t.Fatalf("template dark pixel = %x, want ARGB %x", tplDark.Pixels[:4], wantDark)
	}

	tplLight, err := encodeSNIPixmap(raw, true, false)
	if err != nil {
		t.Fatalf("encodeSNIPixmap template light: %v", err)
	}
	if !bytes.Equal(tplLight.Pixels[:4], want) {
		t.Fatalf("template light pixel = %x, want original ARGB %x", tplLight.Pixels[:4], want)
	}

	// LINUX-10 Pt 2 (MT-14): transparent pixels (A == 0) must zero RGB to
	// 0x00000000 (never 0x00FFFFFF), while semi-transparent pixels stay straight alpha.
	zeroAlpha := makeTestPNG(t, 1, 1, color.NRGBA{R: 0x11, G: 0x22, B: 0x33, A: 0x00})
	tplDarkZero, err := encodeSNIPixmap(zeroAlpha, true, true)
	if err != nil {
		t.Fatalf("encodeSNIPixmap template dark zero-alpha: %v", err)
	}
	if wantZero := []byte{0x00, 0x00, 0x00, 0x00}; !bytes.Equal(tplDarkZero.Pixels[:4], wantZero) {
		t.Fatalf("template dark transparent pixel = %x, want %x", tplDarkZero.Pixels[:4], wantZero)
	}
	plainZero, err := encodeSNIPixmap(zeroAlpha, false, true)
	if err != nil {
		t.Fatalf("encodeSNIPixmap plain zero-alpha: %v", err)
	}
	if wantZero := []byte{0x00, 0x00, 0x00, 0x00}; !bytes.Equal(plainZero.Pixels[:4], wantZero) {
		t.Fatalf("plain transparent pixel = %x, want %x", plainZero.Pixels[:4], wantZero)
	}
}

func TestEncodeNotifyImageScalesLargeImage(t *testing.T) {
	raw := makeTestPNG(t, 512, 256, color.NRGBA{R: 200, G: 100, B: 50, A: 255})
	img, ok := encodeNotifyImage(raw)
	if !ok {
		t.Fatal("encodeNotifyImage returned false")
	}
	if img.Width != 256 || img.Height != 128 {
		t.Fatalf("scaled size = %dx%d, want 256x128", img.Width, img.Height)
	}
	if !img.HasAlpha || img.BitsPerSample != 8 || img.Channels != 4 {
		t.Fatalf("unexpected format: alpha=%v bits=%d ch=%d", img.HasAlpha, img.BitsPerSample, img.Channels)
	}
	if len(img.Data) != int(img.Height*img.Rowstride) {
		t.Fatalf("data len = %d, want %d", len(img.Data), img.Height*img.Rowstride)
	}
}

func TestDBusMenuLayoutAndClickDispatch(t *testing.T) {
	var clicked []int
	tr := &Tray{
		onMenuClick: func(id int) { clicked = append(clicked, id) },
		menuRev:     1,
	}
	tr.rebuildMenuLocked(&driver.Menu{
		Items: []*driver.MenuItem{
			{ID: 10, Type: driver.MenuItemNormal, Label: "Open_File", Enabled: true, Visible: true, Accelerator: "CmdOrCtrl+O"},
			{ID: 11, Type: driver.MenuItemSeparator, Enabled: true, Visible: true},
			{
				ID: 12, Type: driver.MenuItemSubmenu, Label: "Mode", Enabled: true, Visible: true,
				Submenu: &driver.Menu{
					Items: []*driver.MenuItem{
						{ID: 13, Type: driver.MenuItemCheckbox, Label: "Dark", Enabled: true, Visible: true, Checked: true},
					},
				},
			},
		},
	})

	rev, layout, derr := tr.menuGetLayout(0, -1, nil)
	if derr != nil {
		t.Fatalf("menuGetLayout error: %v", derr)
	}
	if rev != 1 || layout.ID != 0 || len(layout.Children) != 3 {
		t.Fatalf("unexpected root layout: rev=%d id=%d children=%d", rev, layout.ID, len(layout.Children))
	}

	first := layout.Children[0].Value().(dbusMenuLayout)
	if got := first.Props["label"].Value().(string); got != "Open__File" {
		t.Fatalf("label = %q, want escaped %q", got, "Open__File")
	}
	sub := layout.Children[2].Value().(dbusMenuLayout)
	if len(sub.Children) != 1 {
		t.Fatalf("submenu children = %d, want 1", len(sub.Children))
	}
	chk := sub.Children[0].Value().(dbusMenuLayout)
	if chk.Props["toggle-type"].Value().(string) != "checkmark" || chk.Props["toggle-state"].Value().(int32) != 1 {
		t.Fatalf("unexpected checkbox props: %+v", chk.Props)
	}

	if err := tr.menuEvent(chk.ID, "clicked", dbus.MakeVariant(""), 0); err != nil {
		t.Fatalf("menuEvent error: %v", err)
	}
	if !slices.Equal(clicked, []int{13}) {
		t.Fatalf("clicked = %v, want [13]", clicked)
	}
}

func TestParseFontFamilyAndButtonLayout(t *testing.T) {
	cases := map[string]string{
		"Cantarell 11":            "Cantarell",
		"Noto Sans Regular 10.5":  "Noto Sans",
		"Inter SemiBold 10pt":     "Inter",
		"DejaVu Sans, Sans 12":    "DejaVu Sans",
		"IBM Plex Sans Medium 11": "IBM Plex Sans",
	}
	for in, want := range cases {
		if got := parseFontFamily(in); got != want {
			t.Errorf("parseFontFamily(%q) = %q, want %q", in, got, want)
		}
	}

	s, e := parseButtonLayout("appmenu:minimize,maximize,close")
	if s != "" || e != "minimize,maximize,close" {
		t.Fatalf("parseButtonLayout = (%q, %q)", s, e)
	}
	s, e = parseButtonLayout("close,minimize:menu")
	if s != "close,minimize" || e != "" {
		t.Fatalf("parseButtonLayout = (%q, %q)", s, e)
	}
}

func TestTrashItemResultPureGo(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", filepath.Join(tmp, "xdg-data"))

	src := filepath.Join(tmp, "hello world.txt")
	if err := os.WriteFile(src, []byte("payload"), 0o600); err != nil {
		t.Fatal(err)
	}
	dst, err := TrashItemResult(src)
	if err != nil {
		t.Fatalf("TrashItemResult: %v", err)
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Fatalf("original file still exists: %v", err)
	}
	data, err := os.ReadFile(dst)
	if err != nil || string(data) != "payload" {
		t.Fatalf("trashed file content = %q err=%v", data, err)
	}
	infoPath := filepath.Join(filepath.Dir(filepath.Dir(dst)), "info", filepath.Base(dst)+".trashinfo")
	infoRaw, err := os.ReadFile(infoPath)
	if err != nil {
		t.Fatalf("read .trashinfo: %v", err)
	}
	gotPath, ok := parseTrashInfoPath(infoRaw)
	if !ok || gotPath != src {
		t.Fatalf("parseTrashInfoPath = (%q, %v), want (%q, true)", gotPath, ok, src)
	}

	// Trashing a second file with the same name must produce a unique slot.
	if err := os.WriteFile(src, []byte("payload2"), 0o600); err != nil {
		t.Fatal(err)
	}
	dst2, err := TrashItemResult(src)
	if err != nil {
		t.Fatalf("second TrashItemResult: %v", err)
	}
	if dst2 == dst {
		t.Fatalf("duplicate trash path %q", dst2)
	}
}

func TestDesktopEntryAndExecParsing(t *testing.T) {
	raw := []byte(`[Desktop Entry]
Type=Application
Name=My App
Path=/var/tmp
Exec=/usr/bin/my-app --flag --url=%u "arg with spaces" %%literal %U
Icon=my-app
MimeType=text/plain;x-scheme-handler/myapp;
`)
	e := parseDesktopEntry("my-app.desktop", "/usr/share/applications/my-app.desktop", raw)
	if e.Name != "My App" || e.Icon != "my-app" || e.WorkingDir != "/var/tmp" || len(e.MimeTypes) != 2 {
		t.Fatalf("unexpected desktop entry: %+v", e)
	}
	args := parseDesktopExec(e.Exec)
	want := []string{"/usr/bin/my-app", "--flag", "--url=", "arg with spaces", "%literal"}
	if !slices.Equal(args, want) {
		t.Fatalf("parseDesktopExec = %q, want %q", args, want)
	}
}

func TestBuildPortalFilters(t *testing.T) {
	filters := buildPortalFilters([]driver.FileFilter{
		{Name: "Images", Extensions: []string{".png", "*"}, MIMETypes: []string{"image/*"}},
	})
	if len(filters) != 1 || filters[0].Name != "Images" {
		t.Fatalf("unexpected filters: %+v", filters)
	}
	if len(filters[0].Rules) != 4 { // *.png, *.PNG, *, image/*
		t.Fatalf("rules = %+v, want 4 rules", filters[0].Rules)
	}
}

func TestATSPIPathsRolesStatesAndDelta(t *testing.T) {
	wid, nid, isRoot, ok := parseATSPIPath(atspiAppRootPath)
	if !ok || !isRoot || wid != 0 || nid != 0 {
		t.Fatalf("parse root = (%d,%d,%v,%v)", wid, nid, isRoot, ok)
	}
	wid, nid, isRoot, ok = parseATSPIPath("/org/a11y/atspi/accessible/etch/w7/n42")
	if !ok || isRoot || wid != 7 || nid != 42 {
		t.Fatalf("parse node = (%d,%d,%v,%v)", wid, nid, isRoot, ok)
	}

	if got := atspiRole(driver.RoleTextField, driver.AccessPassword); got != 40 {
		t.Fatalf("password role = %d, want 40 (ATSPI_ROLE_PASSWORD_TEXT)", got)
	}
	if got := atspiRole(driver.RoleButton, 0); got != 43 {
		t.Fatalf("button role = %d, want 43 (ATSPI_ROLE_BUTTON)", got)
	}
	if got := atspiRole(driver.RoleHeading, 0); got != 83 {
		t.Fatalf("heading role = %d, want 83 (ATSPI_ROLE_HEADING)", got)
	}
	// Verify AT-SPI2 state bit numbers match atspi-constants.h:
	// focused=12, checked=4, editable=7, read_only=43, busy=3, checkable=41, has_popup=42.
	btnBits := atspiStatesBitset(driver.RoleCheckBox, driver.AccessFocusable|driver.AccessChecked|driver.AccessBusy, true, false, driver.PopupMenu, driver.AutoCompleteNone)
	if len(btnBits) != 2 || btnBits[0]&(1<<12) == 0 || btnBits[0]&(1<<4) == 0 || btnBits[0]&(1<<3) == 0 ||
		btnBits[1]&(1<<(41-32)) == 0 || btnBits[1]&(1<<(42-32)) == 0 {
		t.Fatalf("unexpected checkbox state bitset: %x", btnBits)
	}
	if btnBits[0]&(1<<7) != 0 {
		t.Fatalf("checkbox unexpectedly marked editable: %x", btnBits)
	}
	tfBits := atspiStatesBitset(driver.RoleTextField, driver.AccessFocusable, false, false, driver.PopupNone, driver.AutoCompleteList)
	if tfBits[0]&(1<<7) == 0 || tfBits[1]&(1<<(37-32)) == 0 {
		t.Fatalf("editable text field missing editable/autocompletion: %x", tfBits)
	}
	roBits := atspiStatesBitset(driver.RoleTextField, driver.AccessReadOnly, false, false, driver.PopupNone, driver.AutoCompleteNone)
	if roBits[0]&(1<<7) != 0 || roBits[1]&(1<<(43-32)) == 0 {
		t.Fatalf("read-only text field state mismatch: %x", roBits)
	}

	a := NewATSPI(NewBus(nil), nil, nil)
	a.RegisterWindow(1, "Demo", nil)
	a.UpdateTree(1, "Demo", &driver.AccessTree{
		Focus: 10,
		Nodes: []driver.AccessNode{
			{ID: 10, Parent: -1, Role: driver.RoleButton, Label: "Submit"},
			{ID: 30, ParentID: 9999, Role: driver.RoleHeading, Label: "Orphan", Level: 2},
		},
	})
	a.ApplyDelta(1, "Demo", &driver.AccessDelta{
		Upserts: []driver.AccessNode{
			{ID: 20, ParentID: 10, Role: driver.RoleText, Label: "Caption"},
		},
	})
	w := a.windows[1]
	if w == nil || len(w.childrenOf[0]) != 2 || len(w.childrenOf[10]) != 1 || w.childrenOf[10][0] != 20 {
		t.Fatalf("unexpected AT-SPI tree children: %+v", w.childrenOf)
	}
}

func TestURLSchemeRegistrationPureGo(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", filepath.Join(tmp, "data"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))

	if err := RegisterURLScheme("etchtest", "dev.etch.test", "Etch Test"); err != nil {
		t.Fatalf("RegisterURLScheme: %v", err)
	}
	if !IsURLSchemeRegistered("etchtest", "dev.etch.test") {
		t.Fatal("IsURLSchemeRegistered = false after register")
	}
	if err := UnregisterURLScheme("etchtest", "dev.etch.test", "Etch Test"); err != nil {
		t.Fatalf("UnregisterURLScheme: %v", err)
	}
	if IsURLSchemeRegistered("etchtest", "dev.etch.test") {
		t.Fatal("IsURLSchemeRegistered = true after unregister")
	}
}

func TestOpenAtLogin(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))

	if OpenAtLogin("dev.etch.autostart") {
		t.Fatal("OpenAtLogin = true before SetOpenAtLogin")
	}
	if err := SetOpenAtLogin(true, "dev.etch.autostart", "Etch Autostart", "--background"); err != nil {
		t.Fatalf("SetOpenAtLogin(true): %v", err)
	}
	if !OpenAtLogin("dev.etch.autostart") {
		t.Fatal("OpenAtLogin = false after SetOpenAtLogin(true)")
	}
	if err := SetOpenAtLogin(false, "dev.etch.autostart", "", ""); err != nil {
		t.Fatalf("SetOpenAtLogin(false): %v", err)
	}
	if OpenAtLogin("dev.etch.autostart") {
		t.Fatal("OpenAtLogin = true after SetOpenAtLogin(false)")
	}
}

func TestAppImageOf(t *testing.T) {
	tmp := t.TempDir()
	img := filepath.Join(tmp, "App.AppImage")
	_ = os.WriteFile(img, []byte("appimage"), 0o755)
	mount := filepath.Join(tmp, ".mount_App")
	_ = os.MkdirAll(filepath.Join(mount, "usr", "bin"), 0o755)
	inside := filepath.Join(mount, "usr", "bin", "app")
	other := filepath.Join(tmp, "elsewhere", "app")
	for _, c := range []struct {
		name          string
		img, dir, exe string
		want          string
	}{
		{"its own", img, mount, inside, img},
		{"inherited from another", img, mount, other, ""},
		{"the mount itself", img, mount, mount, ""},
		{"none", "", "", inside, ""},
		{"relative", "App.AppImage", mount, inside, ""},
		{"not a file", tmp, mount, inside, ""},
		{"a mount that is gone", img, filepath.Join(tmp, "gone"), inside, ""},
	} {
		if got := appImageOf(c.img, c.dir, c.exe); got != c.want {
			t.Errorf("%s: appImageOf(%q, %q, %q) = %q, want %q", c.name, c.img, c.dir, c.exe, got, c.want)
		}
	}
}

func TestPortalDefaultPath(t *testing.T) {
	dir := t.TempDir()
	filePath := filepath.Join(dir, "report.pdf")
	if err := os.WriteFile(filePath, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		in               string
		save             bool
		wantDir, wantNam string
	}{
		{"", true, "", ""},
		{dir, false, dir, ""},
		{filepath.Join(dir, "missing") + string(filepath.Separator), true, filepath.Join(dir, "missing"), ""},
		{filePath, false, dir, ""},
		{filePath, true, dir, "report.pdf"},
		{"export.pdf", true, "", "export.pdf"},
		{"export.pdf", false, "", ""},
		{"./export.pdf", true, cwd, "export.pdf"},
	} {
		folder, name := portalDefaultPath(tc.in, tc.save)
		if folder != tc.wantDir || name != tc.wantNam {
			t.Errorf("portalDefaultPath(%q, %v) = (%q, %q), want (%q, %q)", tc.in, tc.save, folder, name, tc.wantDir, tc.wantNam)
		}
	}
}

func TestPortalFileOptionsAndURIs(t *testing.T) {
	dir := t.TempDir()
	openOpts := openDialogOptions("wayland:handle1", &driver.OpenDialogOptions{
		DefaultPath: dir,
		ButtonLabel: "Import",
		Multiple:    true,
		OpenFiles:   true,
		Filters:     []driver.FileFilter{{Name: "Markdown", Extensions: []string{"md"}}},
	})
	if m, ok := toBool(openOpts["modal"]); !ok || !m {
		t.Error("open modal want true")
	}
	if m, ok := toBool(openOpts["multiple"]); !ok || !m {
		t.Error("open multiple want true")
	}
	if s, ok := toString(openOpts["accept_label"]); !ok || s != "Import" {
		t.Errorf("open accept_label = %q", s)
	}
	if _, ok := openOpts["filters"]; !ok {
		t.Error("open missing filters")
	}
	wantFolder := append([]byte(dir), 0)
	if b, ok := openOpts["current_folder"].Value().([]byte); !ok || !bytes.Equal(b, wantFolder) {
		t.Errorf("open current_folder = %q, want NUL-terminated %q", b, wantFolder)
	}

	dirOpts := openDialogOptions("", &driver.OpenDialogOptions{
		OpenDirectories: true,
		Filters:         []driver.FileFilter{{Name: "Ignored", Extensions: []string{"txt"}}},
	})
	if d, ok := toBool(dirOpts["directory"]); !ok || !d {
		t.Error("dir dialog missing directory=true")
	}
	if _, ok := dirOpts["filters"]; ok {
		t.Error("dir dialog should omit filters")
	}

	saveOpts := saveDialogOptions("", &driver.SaveDialogOptions{DefaultPath: "notes.md"})
	if s, ok := toString(saveOpts["current_name"]); !ok || s != "notes.md" {
		t.Errorf("save current_name = %q", s)
	}
	if _, ok := saveOpts["current_folder"]; ok {
		t.Error("bare save filename should omit current_folder")
	}

	got := decodeFileURIs(map[string]dbus.Variant{
		"uris": dbus.MakeVariant([]string{
			"file:///tmp/hello%20world.txt",
			"file:///tmp/100%2520.txt",
			"file://evil.example/etc/passwd",
			"https://example.com/ignored",
			"file:///tmp/plain.md",
		}),
	})
	if want := []string{"/tmp/hello world.txt", "/tmp/100%20.txt", "/tmp/plain.md"}; !slices.Equal(got, want) {
		t.Errorf("decodeFileURIs = %v, want %v", got, want)
	}
}

func TestPortalReducesMotion(t *testing.T) {
	v := dbus.MakeVariant
	for _, tc := range []struct {
		name string
		all  map[string]map[string]dbus.Variant
		want bool
	}{
		{"empty", nil, false},
		{"appearance reduced-motion 1", map[string]map[string]dbus.Variant{
			AppearanceSettingsNS: {"reduced-motion": v(uint32(1))},
		}, true},
		{"appearance reduced-motion 0", map[string]map[string]dbus.Variant{
			AppearanceSettingsNS: {"reduced-motion": v(uint32(0))},
		}, false},
		{"gnome animations false", map[string]map[string]dbus.Variant{
			GnomeInterfaceSettingsNS: {"enable-animations": v(false)},
		}, true},
		{"gnome animations true", map[string]map[string]dbus.Variant{
			GnomeInterfaceSettingsNS: {"enable-animations": v(true)},
		}, false},
		{"both reduced", map[string]map[string]dbus.Variant{
			AppearanceSettingsNS:     {"reduced-motion": v(uint32(1))},
			GnomeInterfaceSettingsNS: {"enable-animations": v(false)},
		}, true},
		{"explicit reduced-motion 0 overrides gnome false", map[string]map[string]dbus.Variant{
			AppearanceSettingsNS:     {"reduced-motion": v(uint32(0))},
			GnomeInterfaceSettingsNS: {"enable-animations": v(false)},
		}, false},
		{"wrong type ignored", map[string]map[string]dbus.Variant{
			AppearanceSettingsNS: {"reduced-motion": v(true)},
		}, false},
	} {
		if got := portalReducesMotion(tc.all); got != tc.want {
			t.Errorf("%s: portalReducesMotion = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestNotifyImageFormatsAndByteLength(t *testing.T) {
	encode := func(w, h int, jpg bool) []byte {
		img := image.NewNRGBA(image.Rect(0, 0, w, h))
		for y := range h {
			for x := range w {
				img.SetNRGBA(x, y, color.NRGBA{200, 40, 40, 128})
			}
		}
		var b bytes.Buffer
		var err error
		if jpg {
			err = jpeg.Encode(&b, img, nil)
		} else {
			err = png.Encode(&b, img)
		}
		if err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	for _, tc := range []struct {
		name string
		raw  []byte
		w, h int32
	}{
		{"PNG", encode(64, 48, false), 64, 48},
		{"JPEG", encode(64, 48, true), 64, 48},
		{"large PNG", encode(1024, 512, false), notifyImageBox, notifyImageBox / 2},
	} {
		img, ok := encodeNotifyImage(tc.raw)
		if !ok {
			t.Fatalf("%s: encodeNotifyImage failed", tc.name)
		}
		if img.Width != tc.w || img.Height != tc.h || !img.HasAlpha || img.BitsPerSample != 8 || img.Channels != 4 {
			t.Errorf("%s: got %+v", tc.name, img)
		}
		wantBytes := int((img.Height-1)*img.Rowstride + img.Width*img.Channels*img.BitsPerSample/8)
		if len(img.Data) != wantBytes {
			t.Errorf("%s: len(Data) = %d, want %d", tc.name, len(img.Data), wantBytes)
		}
	}
	if _, ok := encodeNotifyImage([]byte("not an image")); ok {
		t.Error("invalid bytes unexpectedly produced notification image")
	}
}

type trayAppearanceSpy struct {
	changed func()
}

func (*trayAppearanceSpy) Clicked()             {}
func (*trayAppearanceSpy) RightClicked()        {}
func (s *trayAppearanceSpy) AppearanceChanged() { s.changed() }

func TestTrayTemplateAppearance(t *testing.T) {
	for _, template := range []bool{true, false} {
		ink := color.NRGBA{R: 40, G: 90, B: 140, A: 102}
		if template {
			ink = color.NRGBA{R: 0, G: 0, B: 0, A: 102}
		}
		raw := makeTestPNG(t, 1, 1, ink)

		var observed []color.NRGBA
		var tr *Tray
		tr = &Tray{
			handler: &trayAppearanceSpy{changed: func() {
				tr.mu.Lock()
				pix := append([]byte(nil), tr.pixmaps[0].Pixels...)
				tr.mu.Unlock()
				// ARGB32 -> NRGBA
				observed = append(observed, color.NRGBA{R: pix[1], G: pix[2], B: pix[3], A: pix[0]})
			}},
			dark: false,
		}
		if err := tr.SetImage(raw, template); err != nil {
			t.Fatal(err)
		}
		tr.NotifyAppearanceChanged(true)
		tr.NotifyAppearanceChanged(true) // duplicate should not fire callback
		tr.NotifyAppearanceChanged(false)

		darkColor := ink
		if template {
			darkColor = color.NRGBA{R: 255, G: 255, B: 255, A: ink.A}
		}
		if len(observed) != 2 || observed[0] != darkColor || observed[1] != ink {
			t.Errorf("template=%v: observed %v, want [%v %v]", template, observed, darkColor, ink)
		}
		if !bytes.Equal(tr.iconPNG, raw) {
			t.Errorf("template=%v: original PNG not preserved", template)
		}
	}
}

func TestTrashInfoPathEdgeCases(t *testing.T) {
	for _, c := range []struct {
		body string
		want string
		ok   bool
	}{
		{"[Trash Info]\nPath=/home/u/a b.txt\nDeletionDate=2026-11-21T10:00:00\n", "/home/u/a b.txt", true},
		{"[Trash Info]\r\nPath=/home/u/caf%C3%A9.txt\r\n", "/home/u/café.txt", true},
		{"[Trash Info]\nPath=/home/u/a%2Fb.txt\n", "/home/u/a/b.txt", true},
		{"[Trash Info]\nPath=docs/a%20b.txt\n", "docs/a b.txt", true},
		{"[Trash Info]\nDeletionDate=2026-11-21T10:00:00\n", "", false},
		{"[Trash Info]\nPath=%zz\n", "", false},
	} {
		got, ok := parseTrashInfoPath([]byte(c.body))
		if got != c.want || ok != c.ok {
			t.Errorf("parseTrashInfoPath(%q) = (%q, %v), want (%q, %v)", c.body, got, ok, c.want, c.ok)
		}
	}
}

func TestPowerKeepAwakeNeverNil(t *testing.T) {
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/nonexistent/etch-test-bus")
	p := NewPower(NewBus(nil), nil, nil)
	rel := p.KeepAwake(true, "test")
	if rel == nil {
		t.Fatal("KeepAwake returned nil release function")
	}
	rel() // must not panic
}

func TestPowerPrepareForShutdownHandler(t *testing.T) {
	called := 0
	cb := func() { called++ }
	handlePrepareForShutdown(nil, cb)
	handlePrepareForShutdown(&dbus.Signal{}, cb)
	handlePrepareForShutdown(&dbus.Signal{Body: []any{false}}, cb)
	if called != 0 {
		t.Fatalf("expected 0 shutdown calls on false/empty signals, got %d", called)
	}
	handlePrepareForShutdown(&dbus.Signal{Body: []any{true}}, cb)
	if called != 1 {
		t.Fatalf("expected 1 shutdown call on true signal, got %d", called)
	}
}

func TestDesktopEntryIDIgnoresForeignPIDAndOpenPathMissingFails(t *testing.T) {
	t.Setenv("GIO_LAUNCHED_DESKTOP_FILE", "/usr/share/applications/kitty.desktop")
	t.Setenv("GIO_LAUNCHED_DESKTOP_FILE_PID", "1") // not our PID
	t.Setenv("BAMF_DESKTOP_FILE_HINT", "")
	if got := DesktopEntryID(); got == "kitty.desktop" {
		t.Fatalf("DesktopEntryID inherited foreign process desktop file: %q", got)
	}
	if err := OpenPath(nil, "/nonexistent/etch-test-file-12345", ""); err == nil {
		t.Fatal("OpenPath on nonexistent path returned nil error")
	}
}

func TestTrayUpdateItemIgnoresZeroIDRoot(t *testing.T) {
	tr := &Tray{menuRev: 1}
	tr.rebuildMenuLocked(&driver.Menu{
		Items: []*driver.MenuItem{{ID: 1, Label: "Item", Enabled: true, Visible: true}},
	})
	tr.UpdateItem(&driver.MenuItem{ID: 0, Label: "ShouldNotTouchRoot", Enabled: false, Visible: false})
	if _, hasLabel := tr.menuNodes[0].props["label"]; hasLabel {
		t.Fatalf("UpdateItem(ID=0) corrupted root node props: %+v", tr.menuNodes[0].props)
	}
}

func TestRouteParsingChecksFlagsAndLoopback(t *testing.T) {
	downOrLocal := strings.Join([]string{
		"Iface\tDestination\tGateway\tFlags\tRefCnt\tUse\tMetric\tMask\tMTU\tWindow\tIRTT",
		"eth0\t00000000\t0100A8C0\t0002\t0\t0\t100\t00000000\t0\t0\t0",
		"lo\t00000000\t00000000\t0001\t0\t0\t0\t00000000\t0\t0\t0",
		"eth0\t00000000\t0100A8C0\t0003\t0\t0\t100\t00FFFFFF\t0\t0\t0",
	}, "\n")
	if hasDefaultIPv4Route(strings.NewReader(downOrLocal)) {
		t.Fatal("DOWN/loopback/non-default IPv4 route reported online")
	}
	upRoute := "Iface\tDestination\tGateway\tFlags\tRefCnt\tUse\tMetric\tMask\tMTU\tWindow\tIRTT\n" +
		"wlan0\t00000000\t0100A8C0\t0003\t0\t0\t600\t00000000\t0\t0\t0\n"
	if !hasDefaultIPv4Route(strings.NewReader(upRoute)) {
		t.Fatal("valid UP default IPv4 route reported offline")
	}

	v6Down := "00000000000000000000000000000000 00 00000000000000000000000000000000 00 fe800000000000000000000000000001 00000064 00000000 00000000 00000002 eth0\n"
	if hasDefaultIPv6Route(strings.NewReader(v6Down)) {
		t.Fatal("DOWN IPv6 default route reported online")
	}
	v6Up := "00000000000000000000000000000000 00 00000000000000000000000000000000 00 fe800000000000000000000000000001 00000064 00000000 00000000 00000003 eth0\n"
	if !hasDefaultIPv6Route(strings.NewReader(v6Up)) {
		t.Fatal("valid UP IPv6 default route reported offline")
	}
}

func TestMimeAppsMultiHandlerUnregisterAndCLocale(t *testing.T) {
	tmp := t.TempDir()
	cfg := filepath.Join(tmp, "config")
	t.Setenv("XDG_DATA_HOME", filepath.Join(tmp, "data"))
	t.Setenv("XDG_CONFIG_HOME", cfg)
	if err := os.MkdirAll(cfg, 0o755); err != nil {
		t.Fatal(err)
	}
	// Pre-seed CRLF mimeapps.list with multiple handlers on one line.
	listPath := filepath.Join(cfg, "mimeapps.list")
	if err := os.WriteFile(listPath, []byte("[Default Applications]\r\nx-scheme-handler/foo=dev.etch.multi.url-handler.desktop;other.desktop;\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := UnregisterURLScheme("foo", "dev.etch.multi", "Etch"); err != nil {
		t.Fatalf("UnregisterURLScheme: %v", err)
	}
	if got := mimeDefault("x-scheme-handler/foo"); got != "other.desktop" {
		t.Fatalf("mimeDefault after unregister = %q, want other.desktop", got)
	}

	t.Setenv("LC_ALL", "C")
	t.Setenv("LANGUAGE", "zh_CN:en")
	if got := preferredLangPrefixes(); len(got) != 0 {
		t.Fatalf("preferredLangPrefixes under LC_ALL=C = %v, want empty", got)
	}
}

func TestTrayStableMenuIDsAndNoMenuSentinel(t *testing.T) {
	tr := &Tray{menuRev: 1}
	tr.rebuildMenuLocked(nil)
	props := tr.sniPropsLocked()
	if p, _ := toString(props["Menu"]); p != "/NO_DBUSMENU" {
		t.Fatalf("empty menu path = %q, want /NO_DBUSMENU", p)
	}
	if isMenu, ok := toBool(props["ItemIsMenu"]); !ok || isMenu {
		t.Fatalf("empty menu ItemIsMenu = %v (%v), want false", isMenu, ok)
	}

	tr.rebuildMenuLocked(&driver.Menu{Items: []*driver.MenuItem{
		{ID: 100, Label: "First", Visible: true, Enabled: true},
		{ID: 200, Label: "Second", Visible: true, Enabled: true},
	}})
	id100 := tr.menuItemToDBus[100]
	id200 := tr.menuItemToDBus[200]
	if id100 == 0 || id200 == 0 || id100 == id200 {
		t.Fatalf("initial dbus IDs = (%d, %d)", id100, id200)
	}

	// Remove 100, keep 200, add 300: 200 must keep its ID and 300 must not reuse 100's ID.
	tr.rebuildMenuLocked(&driver.Menu{Items: []*driver.MenuItem{
		{ID: 200, Label: "Second", Visible: true, Enabled: true},
		{ID: 300, Label: "Third", Visible: true, Enabled: true},
	}})
	if tr.menuItemToDBus[200] != id200 {
		t.Fatalf("surviving item 200 dbus ID changed: got %d, want %d", tr.menuItemToDBus[200], id200)
	}
	if tr.menuItemToDBus[300] == id100 || tr.menuItemToDBus[300] == id200 {
		t.Fatalf("new item 300 recycled old dbus ID %d (prev: %d, %d)", tr.menuItemToDBus[300], id100, id200)
	}
}

func TestMimeAppsPrecedenceAndCompoundGlobs(t *testing.T) {
	tmp := t.TempDir()
	cfg := filepath.Join(tmp, "config")
	data := filepath.Join(tmp, "data")
	_ = os.MkdirAll(filepath.Join(cfg), 0o755)
	_ = os.MkdirAll(filepath.Join(data, "mime"), 0o755)
	_ = os.MkdirAll(filepath.Join(data, "applications"), 0o755)
	t.Setenv("XDG_CONFIG_HOME", cfg)
	t.Setenv("XDG_CONFIG_DIRS", cfg)
	t.Setenv("XDG_DATA_HOME", data)
	t.Setenv("XDG_DATA_DIRS", data)
	t.Setenv("XDG_CURRENT_DESKTOP", "")

	// Compound glob *.tar.gz must beat *.gz even though stdlib mime knows .gz.
	_ = os.WriteFile(filepath.Join(data, "mime", "globs2"), []byte(
		"50:application/gzip:*.gz\n50:application/x-compressed-tar:*.tar.gz\n",
	), 0o644)
	if got := guessMIMEType("/tmp/backup.tar.gz"); got != "application/x-compressed-tar" {
		t.Fatalf("guessMIMEType(backup.tar.gz) = %q, want application/x-compressed-tar", got)
	}

	// Higher-priority file has [Added Associations] + [Removed Associations];
	// lower-priority file has [Default Applications] which must take precedence over Added.
	_ = os.WriteFile(filepath.Join(cfg, "mimeapps.list"), []byte(
		"[Added Associations]\ntext/plain=added.desktop;\n[Removed Associations]\ntext/plain=removed.desktop;\n",
	), 0o644)
	_ = os.WriteFile(filepath.Join(data, "applications", "mimeapps.list"), []byte(
		"[Default Applications]\ntext/plain=default.desktop;\n",
	), 0o644)
	defs, added, removed := lookupMimeApps("text/plain")
	if !slices.Equal(defs, []string{"default.desktop"}) || !slices.Equal(added, []string{"added.desktop"}) || !removed["removed.desktop"] {
		t.Fatalf("lookupMimeApps = defs=%v added=%v removed=%v", defs, added, removed)
	}
}

func TestBusSignalSubPartialFilterAndATSPISubtreeExport(t *testing.T) {
	sig := &dbus.Signal{Path: "/a", Name: "org.example.Iface.Changed"}
	if !(signalSub{filter: signalFilter{Iface: "org.example.Iface"}}).matches(sig) {
		t.Fatal("iface-only filter failed to match")
	}
	if (signalSub{filter: signalFilter{Iface: "org.other.Iface"}}).matches(sig) {
		t.Fatal("iface-only filter matched wrong interface")
	}
	if !(signalSub{filter: signalFilter{Member: "Changed"}}).matches(sig) {
		t.Fatal("member-only filter failed to match")
	}
	if (signalSub{filter: signalFilter{Member: "Other"}}).matches(sig) {
		t.Fatal("member-only filter matched wrong member")
	}

	// Verify live D-Bus ExportSubtreeWithMap methods (Properties.Get/Set & Action.GetName)
	// when a session bus is available.
	conn, err := dbus.SessionBusPrivate()
	if err != nil {
		t.Skip("no D-Bus session bus")
	}
	defer func() { _ = conn.Close() }()

	gotActionCh := make(chan driver.SurfaceEvent, 1)
	a := NewATSPI(NewBus(nil), nil, nil)
	a.RegisterWindow(77, "AT-SPI Test", func(ev driver.SurfaceEvent) { gotActionCh <- ev })
	a.UpdateTree(77, "AT-SPI Test", &driver.AccessTree{
		Nodes: []driver.AccessNode{
			{ID: 10, Parent: -1, Role: driver.RoleSlider, Label: "Volume", Now: 25, Min: 0, Max: 100, Actions: driver.ActionSetValue},
			{ID: 11, Parent: -1, Role: driver.RoleButton, Label: "Mute", Actions: driver.ActionPress},
		},
	})
	if err := a.exportRoot(conn); err != nil {
		t.Fatalf("exportRoot: %v", err)
	}
	if err := conn.Auth(nil); err != nil {
		t.Fatalf("Auth: %v", err)
	}
	if err := conn.Hello(); err != nil {
		t.Fatalf("Hello: %v", err)
	}
	a.mu.Lock()
	a.busName = conn.Names()[0]
	a.mu.Unlock()
	client, err := dbus.ConnectSessionBus()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()

	obj := client.Object(a.busName, a.nodePath(77, 10))
	var nameVar dbus.Variant
	if err := obj.Call("org.freedesktop.DBus.Properties.Get", 0, atspiAccessIface, "Name").Store(&nameVar); err != nil {
		t.Fatalf("AT-SPI Properties.Get failed (broken ExportSubtreeWithMap?): %v", err)
	}
	if got, _ := toString(nameVar); got != "Volume" {
		t.Fatalf("AT-SPI Name = %q, want Volume", got)
	}
	// RoleSlider with only ActionSetValue exposes values via org.a11y.atspi.Value and 0 AT-SPI Actions.
	var sliderNActionsVar dbus.Variant
	if err := obj.Call("org.freedesktop.DBus.Properties.Get", 0, atspiActionIface, "NActions").Store(&sliderNActionsVar); err != nil {
		t.Fatalf("AT-SPI slider Properties.Get(NActions) failed: %v", err)
	}
	if got, ok := sliderNActionsVar.Value().(int32); !ok || got != 0 {
		t.Fatalf("AT-SPI slider NActions = %v (ok=%v), want 0", sliderNActionsVar.Value(), ok)
	}
	var sliderActName string
	if err := obj.Call(atspiActionIface+".GetName", 0, int32(0)).Store(&sliderActName); err != nil {
		t.Fatalf("AT-SPI slider Action.GetName failed: %v", err)
	}
	if sliderActName != "" {
		t.Fatalf("AT-SPI slider Action.GetName(0) = %q, want empty", sliderActName)
	}
	if err := obj.Call("org.freedesktop.DBus.Properties.Set", 0, atspiValueIface, "CurrentValue", dbus.MakeVariant(float64(75))).Err; err != nil {
		t.Fatalf("AT-SPI Properties.Set(CurrentValue) failed: %v", err)
	}
	gotAction := <-gotActionCh
	if gotAction.Action != driver.AccessSetValue || gotAction.Text != "75" {
		t.Fatalf("CurrentValue Set dispatched %+v, want AccessSetValue Text=75", gotAction)
	}

	// Verify RoleButton exposes AT-SPI Action.NActions == 1 and Action.GetName(0) == "click" over D-Bus.
	btnObj := client.Object(a.busName, a.nodePath(77, 11))
	var btnNActionsVar dbus.Variant
	if err := btnObj.Call("org.freedesktop.DBus.Properties.Get", 0, atspiActionIface, "NActions").Store(&btnNActionsVar); err != nil {
		t.Fatalf("AT-SPI button Properties.Get(NActions) failed: %v", err)
	}
	if got, ok := btnNActionsVar.Value().(int32); !ok || got != 1 {
		t.Fatalf("AT-SPI button NActions = %v (ok=%v), want 1", btnNActionsVar.Value(), ok)
	}
	var btnActName string
	if err := btnObj.Call(atspiActionIface+".GetName", 0, int32(0)).Store(&btnActName); err != nil {
		t.Fatalf("AT-SPI button Action.GetName failed: %v", err)
	}
	if btnActName != "click" {
		t.Fatalf("AT-SPI button Action.GetName(0) = %q, want click", btnActName)
	}
}

func TestAwaitSecretPromptSignal(t *testing.T) {
	prompt := dbus.ObjectPath("/org/freedesktop/secrets/prompt/p1")
	const owner = ":1.1"

	ctx, cancel := context.WithCancel(context.Background())
	ch := make(chan *dbus.Signal, 4)
	cancel()
	if err := awaitSecretPromptSignal(ctx, ch, owner, prompt); err == nil || !strings.Contains(err.Error(), "closed") {
		t.Fatalf("canceled context: err = %v, want connection closed", err)
	}

	// Spoofed Completed and spoofed NameOwnerChanged must be ignored until an
	// authentic Completed signal arrives from expectedOwner.
	ch <- &dbus.Signal{Sender: ":1.evil", Path: prompt, Name: secretPromptIface + ".Completed", Body: []any{true}}
	ch <- &dbus.Signal{Sender: ":1.evil", Path: dbusPath, Name: dbusDest + ".NameOwnerChanged", Body: []any{secretDest, owner, ""}}
	ch <- &dbus.Signal{Sender: owner, Path: prompt, Name: secretPromptIface + ".Completed", Body: []any{"malformed"}}
	ch <- &dbus.Signal{Sender: owner, Path: prompt, Name: secretPromptIface + ".Completed", Body: []any{false}}
	if err := awaitSecretPromptSignal(context.Background(), ch, owner, prompt); err != nil {
		t.Fatalf("completed prompt: err = %v", err)
	}

	ch <- &dbus.Signal{Sender: owner, Path: prompt, Name: secretPromptIface + ".Completed", Body: []any{true}}
	if err := awaitSecretPromptSignal(context.Background(), ch, owner, prompt); err == nil || !strings.Contains(err.Error(), "dismissed") {
		t.Fatalf("dismissed prompt: err = %v, want dismissed", err)
	}

	// Delayed startup notification for our own owner must not abort the prompt.
	ch <- &dbus.Signal{Sender: dbusDest, Path: dbusPath, Name: dbusDest + ".NameOwnerChanged", Body: []any{secretDest, "", owner}}
	ch <- &dbus.Signal{Sender: owner, Path: prompt, Name: secretPromptIface + ".Completed", Body: []any{false}}
	if err := awaitSecretPromptSignal(context.Background(), ch, owner, prompt); err != nil {
		t.Fatalf("own owner acquisition before completion: err = %v", err)
	}

	ch <- &dbus.Signal{Sender: dbusDest, Path: dbusPath, Name: dbusDest + ".NameOwnerChanged", Body: []any{secretDest, owner, ""}}
	if err := awaitSecretPromptSignal(context.Background(), ch, owner, prompt); err == nil || !strings.Contains(err.Error(), "daemon exited") {
		t.Fatalf("daemon exit: err = %v, want daemon exited", err)
	}
}
