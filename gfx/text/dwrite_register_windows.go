//go:build windows && (amd64 || arm64)

package text

import (
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"
)

func (e *dwrite) register(data []byte, family string) error {
	e.long = nil
	if e.factory5 == 0 {
		return errors.New("etch: adding fonts needs Windows 10 version 1703 or later")
	}
	if len(data) == 0 {
		return errors.New("etch: no font data")
	}
	// With an owner, the loader keeps a pointer to the data rather than
	// a copy of it (fontData). DirectWrite AddRefs owner on success; our
	// temporary caller ref is dropped when register returns so failed
	// registrations or closed engines unpin data automatically.
	owner := acquireFontData(data)
	defer fontOwnerRelease(owner)

	// Validate data with a temporary in-memory loader before registering it
	// with e.loader: IDWriteInMemoryFontFileLoader retains its ownerObject
	// references until the loader itself is unregistered and released, so
	// adding invalid font data directly to e.loader would keep that buffer
	// pinned for the lifetime of the engine.
	names, err := e.probeFontNames(data, owner)
	if err != nil {
		return err
	}

	createdLoader := false
	if e.loader == 0 {
		var loader uintptr
		if hr := call(e.factory5, factory5CreateInMemoryFontFileLoader, uintptr(unsafe.Pointer(&loader))); failed(hr) {
			return fmt.Errorf("etch: cannot add font (HRESULT %#08x)", uint32(hr))
		}
		if hr := call(e.factory, factoryRegisterFontFileLoader, loader); failed(hr) {
			release(loader)
			return fmt.Errorf("etch: cannot add font (HRESULT %#08x)", uint32(hr))
		}
		e.loader = loader
		createdLoader = true
	}
	dropEmptyLoader := func() {
		if createdLoader && len(e.app) == 0 && e.loader != 0 {
			call(e.factory, factoryUnregisterFontFileLoader, e.loader)
			release(e.loader)
			e.loader = 0
		}
	}

	var file uintptr
	if hr := call(e.loader, loaderCreateInMemoryFontFileReference, e.factory, uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)), owner, uintptr(unsafe.Pointer(&file))); failed(hr) {
		dropEmptyLoader()
		return fmt.Errorf("etch: cannot add font (HRESULT %#08x)", uint32(hr))
	}
	// A family the app gives holds only the files registered under it, as
	// on macOS: their faces again, under it rather than their own family,
	// unless it is their own (#1224).
	font := appFont{file: file, names: names, gave: names}
	alias := names[0]
	if family != "" {
		font.gave = []string{family}
	}
	if family != "" && !strings.EqualFold(family, names[0]) {
		alias = family
		if a, ok := e.aliases[strings.ToLower(family)]; ok {
			alias = a
		}
		set, err := e.fileSet(file)
		if err != nil {
			release(file)
			dropEmptyLoader()
			return err
		}
		font.given = givenFaces(set, alias)
		release(set)
		if len(font.given) == 0 {
			release(file)
			dropEmptyLoader()
			return errors.New("etch: cannot add font under another family name")
		}
	}
	coll, err := e.newCollection(append(e.app, font))
	if err != nil {
		for _, f := range font.given {
			release(f.ref)
		}
		release(file)
		dropEmptyLoader()
		return err
	}
	e.app = append(e.app, font)
	release(e.custom)
	e.custom = coll
	for _, name := range names {
		e.aliases[strings.ToLower(name)] = name
	}
	if family != "" {
		e.aliases[strings.ToLower(family)] = alias
		// Listed under the name the app gave it, which is the one it uses.
		e.names = append(e.names, family)
	} else {
		e.names = append(e.names, names...)
	}
	for _, f := range e.formats {
		release(f)
	}
	clear(e.formats)
	var droppedCustom map[uintptr]struct{}
	for k, f := range e.faces {
		if k.custom {
			if droppedCustom == nil {
				droppedCustom = map[uintptr]struct{}{}
			}
			droppedCustom[f.face] = struct{}{}
			delete(e.thin, f.face)
			delete(e.faceNames, f.face)
			release(f.face)
			delete(e.faces, k)
		}
	}
	if len(droppedCustom) > 0 {
		for fk := range e.fonts {
			if _, ok := droppedCustom[fk.face]; ok {
				delete(e.fonts, fk)
			}
		}
	}
	for _, fb := range e.fallbacks {
		release(fb)
	}
	clear(e.fallbacks)
	clear(e.numbers)
	clear(e.wholes)
	clear(e.wrapFonts)
	return nil
}

// probeFontNames validates data with a short-lived in-memory font file loader
// and returns its English family names. Unregistering and releasing the
// temporary loader ensures invalid buffers do not remain pinned inside e.loader.
func (e *dwrite) probeFontNames(data []byte, owner uintptr) ([]string, error) {
	var loader uintptr
	if hr := call(e.factory5, factory5CreateInMemoryFontFileLoader, uintptr(unsafe.Pointer(&loader))); failed(hr) {
		return nil, fmt.Errorf("etch: cannot add font (HRESULT %#08x)", uint32(hr))
	}
	if hr := call(e.factory, factoryRegisterFontFileLoader, loader); failed(hr) {
		release(loader)
		return nil, fmt.Errorf("etch: cannot add font (HRESULT %#08x)", uint32(hr))
	}
	defer func() {
		call(e.factory, factoryUnregisterFontFileLoader, loader)
		release(loader)
	}()

	var file uintptr
	if hr := call(loader, loaderCreateInMemoryFontFileReference, e.factory, uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)), owner, uintptr(unsafe.Pointer(&file))); failed(hr) {
		return nil, fmt.Errorf("etch: cannot add font (HRESULT %#08x)", uint32(hr))
	}
	defer release(file)

	set, err := e.fileSet(file)
	if err != nil {
		return nil, err
	}
	defer release(set)

	var names []string
	if one, err := e.collectionOf(set); err == nil {
		names = familyNames(one)
		release(one)
	}
	if len(names) == 0 {
		return nil, errors.New("etch: cannot add font: not a font DirectWrite reads")
	}
	return names, nil
}

// fontData tracks per-buffer COM IUnknown owners (fontBufferOwner) passed to
// DirectWrite's in-memory font file loader so registered font slices are read
// in place without copying, while pinning each buffer only while DirectWrite
// holds references to it (unpinning immediately on validation failure or when
// all owning engines close). All owners share one static 3-entry COM vtbl
// initialized via sync.Once so registering fonts never allocates extra
// syscall.NewCallback slots.
var fontData struct {
	mu     sync.Mutex
	owners map[*byte]*fontBufferOwner
	byPtr  map[uintptr]*fontBufferOwner
}

var (
	fontOwnerVtblOnce sync.Once
	fontOwnerVtbl     [3]uintptr
)

func getFontOwnerVtbl() *[3]uintptr {
	fontOwnerVtblOnce.Do(func() {
		fontOwnerVtbl = [3]uintptr{
			syscall.NewCallback(fontOwnerQueryInterface),
			syscall.NewCallback(fontOwnerAddRef),
			syscall.NewCallback(fontOwnerRelease),
		}
	})
	return &fontOwnerVtbl
}

type fontBufferOwner struct {
	vtbl   *[3]uintptr
	refs   atomic.Int64
	data   []byte
	key    *byte
	pinner runtime.Pinner
}

// acquireFontData pins data for the lifetime of DirectWrite references and
// returns its COM IUnknown pointer holding a temporary caller reference that
// must be dropped with fontOwnerRelease once CreateInMemoryFontFileReference
// returns.
func acquireFontData(data []byte) uintptr {
	vtbl := getFontOwnerVtbl()
	p := &data[0]
	fontData.mu.Lock()
	defer fontData.mu.Unlock()
	if fontData.owners == nil {
		fontData.owners = map[*byte]*fontBufferOwner{}
		fontData.byPtr = map[uintptr]*fontBufferOwner{}
	}
	if o := fontData.owners[p]; o != nil {
		for {
			r := o.refs.Load()
			if r <= 0 {
				break
			}
			if o.refs.CompareAndSwap(r, r+1) {
				return uintptr(unsafe.Pointer(o))
			}
		}
	}
	o := &fontBufferOwner{
		vtbl: vtbl,
		data: data,
		key:  p,
	}
	o.refs.Store(1)
	o.pinner.Pin(o)
	o.pinner.Pin(p)
	addr := uintptr(unsafe.Pointer(o))
	fontData.owners[p] = o
	fontData.byPtr[addr] = o
	return addr
}

func fontOwnerQueryInterface(this, iid, out uintptr) uintptr {
	if out == 0 {
		return 0x80004003 // E_POINTER
	}
	if this != 0 && iid != 0 && *(*guid)(ptr(iid)) == iidIUnknown {
		fontOwnerAddRef(this)
		*(*uintptr)(ptr(out)) = this
		return 0
	}
	*(*uintptr)(ptr(out)) = 0
	return errNoInterface
}

func fontOwnerAddRef(this uintptr) uintptr {
	if this == 0 {
		return 0
	}
	return uintptr(uint32((*fontBufferOwner)(ptr(this)).refs.Add(1)))
}

func fontOwnerRelease(this uintptr) uintptr {
	if this == 0 {
		return 0
	}
	o := (*fontBufferOwner)(ptr(this))
	n := o.refs.Add(-1)
	if n == 0 {
		fontData.mu.Lock()
		if fontData.owners[o.key] == o {
			delete(fontData.owners, o.key)
		}
		delete(fontData.byPtr, this)
		fontData.mu.Unlock()
		o.pinner.Unpin()
		o.data = nil
		return 0
	}
	if n < 0 {
		o.refs.Store(0)
		return 0
	}
	return uintptr(uint32(n))
}

// newCollection returns a font collection of the app's fonts.
func (e *dwrite) newCollection(fonts []appFont) (uintptr, error) {
	set, err := e.newFontSet(fonts)
	if err != nil {
		return 0, err
	}
	defer release(set)
	return e.collectionOf(set)
}

// fileSet returns a font set of the faces of a font file.
func (e *dwrite) fileSet(file uintptr) (uintptr, error) {
	var builder, set uintptr
	if hr := call(e.factory5, factory5CreateFontSetBuilder, uintptr(unsafe.Pointer(&builder))); failed(hr) {
		return 0, fmt.Errorf("etch: cannot add font (HRESULT %#08x)", uint32(hr))
	}
	defer release(builder)
	if hr := call(builder, builderAddFontFile, file); failed(hr) {
		return 0, fmt.Errorf("etch: cannot add font (HRESULT %#08x)", uint32(hr))
	}
	if hr := call(builder, builderCreateFontSet, uintptr(unsafe.Pointer(&set))); failed(hr) {
		return 0, fmt.Errorf("etch: cannot add font (HRESULT %#08x)", uint32(hr))
	}
	return set, nil
}

// newFontSet returns a font set of the app's fonts: each under its own
// families, but for those the app gives other fonts, and again under the
// family the app gave it. So a family the app gives holds only the files
// it gave it, and the faces of a family that declare the same weight, as
// Selawik's Light and Semilight, are told apart whichever the app
// registers first (#1224).
func (e *dwrite) newFontSet(fonts []appFont) (uintptr, error) {
	taken := map[string]bool{}
	for _, f := range fonts {
		for _, name := range f.gave {
			taken[strings.ToLower(name)] = true
		}
	}
	var builder, set uintptr
	if hr := call(e.factory5, factory5CreateFontSetBuilder, uintptr(unsafe.Pointer(&builder))); failed(hr) {
		return 0, fmt.Errorf("etch: cannot add font (HRESULT %#08x)", uint32(hr))
	}
	defer release(builder)
	var own []givenFace // faces under the own families a font keeps
	defer func() {
		for _, f := range own {
			release(f.ref)
		}
	}()
	add := func(given []givenFace) error {
		for _, f := range given {
			props := make([]dwFontProperty, len(f.props))
			for i, p := range f.props {
				props[i] = dwFontProperty{p.id, &utf16z(p.value)[0], &utf16z(p.locale)[0]}
			}
			hr := call(builder, builderAddFontFaceReference, f.ref, uintptr(unsafe.Pointer(&props[0])), uintptr(len(props)))
			runtime.KeepAlive(props)
			if failed(hr) {
				return fmt.Errorf("etch: cannot add font under another family name (HRESULT %#08x)", uint32(hr))
			}
		}
		return nil
	}
	for _, f := range fonts {
		gave := func(name string) bool {
			return slices.ContainsFunc(f.gave, func(g string) bool { return strings.EqualFold(g, name) })
		}
		keep := slices.DeleteFunc(slices.Clone(f.names), func(name string) bool { return taken[strings.ToLower(name)] && !gave(name) })
		if len(keep) == len(f.names) {
			if hr := call(builder, builderAddFontFile, f.file); failed(hr) {
				return 0, fmt.Errorf("etch: cannot add font (HRESULT %#08x)", uint32(hr))
			}
		} else if len(keep) > 0 {
			one, err := e.fileSet(f.file)
			if err != nil {
				return 0, err
			}
			for _, name := range keep {
				faces := givenFaces(one, name)
				own = append(own, faces...)
				if err := add(faces); err != nil {
					release(one)
					return 0, err
				}
			}
			release(one)
		}
		if err := add(f.given); err != nil {
			return 0, err
		}
	}
	if hr := call(builder, builderCreateFontSet, uintptr(unsafe.Pointer(&set))); failed(hr) {
		return 0, fmt.Errorf("etch: cannot add font (HRESULT %#08x)", uint32(hr))
	}
	return set, nil
}

// collectionOf returns the font collection of a font set.
func (e *dwrite) collectionOf(set uintptr) (uintptr, error) {
	var coll uintptr
	if hr := call(e.factory5, factory3CreateFontCollectionFromFontSet, set, uintptr(unsafe.Pointer(&coll))); failed(hr) {
		return 0, fmt.Errorf("etch: cannot add font (HRESULT %#08x)", uint32(hr))
	}
	return coll, nil
}

// givenFaces returns the faces of a font set under a family the app gives
// them: each with its own properties, its weight, stretch and style among
// them, but for its family names, which are family.
func givenFaces(set uintptr, family string) []givenFace {
	var out []givenFace
	for i := range uint32(call(set, setGetFontCount)) {
		var ref uintptr
		if failed(call(set, setGetFontFaceReference, uintptr(i), uintptr(unsafe.Pointer(&ref)))) {
			continue
		}
		f := givenFace{ref: ref}
		for id := uint32(propertyWWSFamilyName); id <= propertyTypographicFaceName; id++ {
			switch id {
			case propertyWWSFamilyName, propertyTypographicFamilyName, propertyWin32FamilyName:
				f.props = append(f.props, fontProperty{id, family, "en-us"})
				continue
			}
			var exists int32
			var strs uintptr
			if failed(call(set, setGetPropertyValues, uintptr(i), uintptr(id), uintptr(unsafe.Pointer(&exists)), uintptr(unsafe.Pointer(&strs)))) || strs == 0 {
				continue // as the typographic face name before Windows 10 1709
			}
			for j := range uint32(call(strs, stringsGetCount)) {
				f.props = append(f.props, fontProperty{id,
					localizedString(strs, j, stringsGetStringLength, stringsGetString),
					localizedString(strs, j, stringsGetLocaleNameLength, stringsGetLocaleName)})
			}
			release(strs)
		}
		out = append(out, f)
	}
	return out
}

// appFamilies lists the families of the app's fonts, monospaced when
// their regular font in the app's collection is.
func (e *dwrite) appFamilies() []FontFamily {
	if len(e.names) == 0 {
		return nil
	}
	mono := map[string]bool{} // by the family's own name
	for _, f := range collectionFamilies(e.custom) {
		mono[f.Name] = f.Monospaced
	}
	out := make([]FontFamily, len(e.names))
	for i, name := range e.names {
		out[i] = FontFamily{Name: name, Monospaced: mono[e.aliases[strings.ToLower(name)]]}
	}
	return out
}

// systemFamilies lists the system collection's families, which hold none
// of the app's, monospaced when their regular font IDWriteFont1 (Windows 8
// and later) calls so: DirectWrite's shared factory is thread-safe.
func (e *dwrite) systemFamilies() func() []FontFamily {
	coll := e.system
	if coll == 0 {
		return nil
	}
	call(coll, comAddRef)
	return func() []FontFamily {
		defer release(coll)
		return collectionFamilies(coll)
	}
}

// familyNames returns the English names of a collection's families.
func familyNames(coll uintptr) []string {
	var names []string
	eachFamily(coll, func(fam uintptr, name string) { names = append(names, name) })
	return names
}

// collectionFamilies returns the families of a collection, by their
// English names.
func collectionFamilies(coll uintptr) []FontFamily {
	var out []FontFamily
	eachFamily(coll, func(fam uintptr, name string) {
		out = append(out, FontFamily{Name: name, Monospaced: monospaced(fam)})
	})
	return out
}

// eachFamily calls fn with each family of a collection and its English
// name.
func eachFamily(coll uintptr, fn func(fam uintptr, name string)) {
	if coll == 0 {
		return
	}
	n := uint32(call(coll, collectionGetFontFamilyCount))
	for i := range n {
		var fam, strs uintptr
		if failed(call(coll, collectionGetFontFamily, uintptr(i), uintptr(unsafe.Pointer(&fam)))) {
			continue
		}
		if !failed(call(fam, familyGetFamilyNames, uintptr(unsafe.Pointer(&strs)))) {
			if name := englishName(strs); name != "" {
				fn(fam, name)
			}
			release(strs)
		}
		release(fam)
	}
}

// monospaced reports whether a family's regular font is monospaced.
func monospaced(fam uintptr) bool {
	var font uintptr
	if failed(call(fam, familyGetFirstMatchingFont, 400, fontStretchNormal, dwStyle(false), uintptr(unsafe.Pointer(&font)))) {
		return false
	}
	defer release(font)
	font1 := queryInterface(font, &iidIDWriteFont1)
	if font1 == 0 {
		return false
	}
	defer release(font1)
	return call(font1, font1IsMonospacedFont) != 0
}

// englishName returns the English name of localized strings, or their
// first.
func englishName(strs uintptr) string {
	var index uint32
	var exists int32
	en := utf16z("en-us")
	call(strs, stringsFindLocaleName, uintptr(unsafe.Pointer(&en[0])), uintptr(unsafe.Pointer(&index)), uintptr(unsafe.Pointer(&exists)))
	if exists == 0 {
		index = 0
	}
	return localizedString(strs, index, stringsGetStringLength, stringsGetString)
}

// localizedString returns a string of localized strings, or its locale
// name, by the methods of its length and of it.
func localizedString(strs uintptr, index uint32, length, get int) string {
	var n uint32
	if failed(call(strs, length, uintptr(index), uintptr(unsafe.Pointer(&n)))) {
		return ""
	}
	buf := make([]uint16, n+1)
	if failed(call(strs, get, uintptr(index), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))) {
		return ""
	}
	return syscall.UTF16ToString(buf)
}
