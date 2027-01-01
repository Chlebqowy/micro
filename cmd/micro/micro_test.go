package main

import (
	"fmt"
	"log"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-errors/errors"
	"github.com/micro-editor/micro/v2/internal/action"
	"github.com/micro-editor/micro/v2/internal/buffer"
	"github.com/micro-editor/micro/v2/internal/config"
	"github.com/micro-editor/micro/v2/internal/screen"
	"github.com/micro-editor/micro/v2/internal/util"
	"github.com/micro-editor/tcell/v2"
	"github.com/stretchr/testify/assert"
)

var tempDir string
var sim tcell.SimulationScreen

func init() {
	screen.Events = make(chan tcell.Event, 8)
}

func startup(args []string) (tcell.SimulationScreen, error) {
	var err error

	tempDir, err = os.MkdirTemp("", "micro_test")
	if err != nil {
		return nil, err
	}
	err = config.InitConfigDir(tempDir)
	if err != nil {
		return nil, err
	}

	config.InitRuntimeFiles(true)
	config.InitPlugins()

	err = config.ReadSettings()
	if err != nil {
		return nil, err
	}
	err = config.InitGlobalSettings()
	if err != nil {
		return nil, err
	}

	s, err := screen.InitSimScreen()
	if err != nil {
		return nil, err
	}

	defer func() {
		if err := recover(); err != nil {
			screen.Screen.Fini()
			fmt.Println("Micro encountered an error:", err)
			// immediately backup all buffers with unsaved changes
			for _, b := range buffer.OpenBuffers {
				if b.Modified() {
					b.Backup()
				}
			}
			// Print the stack trace too
			log.Fatalf(errors.Wrap(err, 2).ErrorStack())
		}
	}()

	err = config.LoadAllPlugins()
	if err != nil {
		screen.TermMessage(err)
	}

	action.InitBindings()
	action.InitCommands()

	err = config.InitColorscheme()
	if err != nil {
		return nil, err
	}

	b := LoadInput(args)

	if len(b) == 0 {
		return nil, errors.New("No buffers opened")
	}

	action.InitTabs(b)
	action.InitGlobals()

	err = config.RunPluginFn("init")
	if err != nil {
		return nil, err
	}

	s.InjectResize()
	handleEvent()

	return s, nil
}

func cleanup() {
	os.RemoveAll(tempDir)
}

func handleEvent() {
	screen.Lock()
	e := screen.Screen.PollEvent()
	screen.Unlock()
	if e != nil {
		screen.Events <- e
	}

	for len(screen.DrawChan()) > 0 || len(screen.Events) > 0 {
		DoEvent()
	}
}

func injectKey(key tcell.Key, r rune, mod tcell.ModMask) {
	sim.InjectKey(key, r, mod)
	handleEvent()
}

func injectMouse(x, y int, buttons tcell.ButtonMask, mod tcell.ModMask) {
	sim.InjectMouse(x, y, buttons, mod)
	handleEvent()
}

func injectString(str string) {
	// the tcell simulation screen event channel can only handle
	// 10 events at once, so we need to divide up the key events
	// into chunks of 10 and handle the 10 events before sending
	// another chunk of events
	iters := len(str) / 10
	extra := len(str) % 10

	for i := 0; i < iters; i++ {
		s := i * 10
		e := i*10 + 10
		sim.InjectKeyBytes([]byte(str[s:e]))
		for i := 0; i < 10; i++ {
			handleEvent()
		}
	}

	sim.InjectKeyBytes([]byte(str[len(str)-extra:]))
	for i := 0; i < extra; i++ {
		handleEvent()
	}
}

func openFile(file string) {
	injectKey(tcell.KeyCtrlE, rune(tcell.KeyCtrlE), tcell.ModCtrl)
	injectString(fmt.Sprintf("open %s", file))
	injectKey(tcell.KeyEnter, rune(tcell.KeyEnter), tcell.ModNone)
}

func findBuffer(file string) *buffer.Buffer {
	var buf *buffer.Buffer
	file = util.ResolvePath(file)
	for _, b := range buffer.OpenBuffers {
		if b.AbsPath == file {
			buf = b
		}
	}
	return buf
}

func createTestFile(t *testing.T, content string) string {
	f, err := os.CreateTemp(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}()

	if _, err := f.WriteString(content); err != nil {
		t.Fatal(err)
	}

	return f.Name()
}

func TestMain(m *testing.M) {
	var err error
	sim, err = startup([]string{})
	if err != nil {
		log.Fatalln(err)
	}

	retval := m.Run()
	cleanup()

	os.Exit(retval)
}

func TestSimpleEdit(t *testing.T) {
	file := createTestFile(t, "base content")

	openFile(file)

	if findBuffer(file) == nil {
		t.Fatalf("Could not find buffer %s", file)
	}

	injectKey(tcell.KeyEnter, rune(tcell.KeyEnter), tcell.ModNone)
	injectKey(tcell.KeyUp, 0, tcell.ModNone)
	injectString("first line")

	// test both kinds of backspace
	for i := 0; i < len("ne"); i++ {
		injectKey(tcell.KeyBackspace, rune(tcell.KeyBackspace), tcell.ModNone)
	}
	for i := 0; i < len(" li"); i++ {
		injectKey(tcell.KeyBackspace2, rune(tcell.KeyBackspace2), tcell.ModNone)
	}
	injectString("foobar")

	injectKey(tcell.KeyCtrlS, rune(tcell.KeyCtrlS), tcell.ModCtrl)

	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}

	assert.Equal(t, "firstfoobar\nbase content\n", string(data))
}

func TestSaveExternallyModified(t *testing.T) {
	file := createTestFile(t, "base content\n")

	openFile(file)

	b := findBuffer(file)
	if b == nil {
		t.Fatalf("Could not find buffer %s", file)
	}

	if err := os.WriteFile(file, []byte("external change\n"), 0644); err != nil {
		t.Fatal(err)
	}
	modTime := b.ModTime.Add(time.Minute)
	if err := os.Chtimes(file, modTime, modTime); err != nil {
		t.Fatal(err)
	}

	injectKey(tcell.KeyCtrlS, rune(tcell.KeyCtrlS), tcell.ModCtrl)

	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	assert.Equal(t, "external change\n", string(data))

	injectString("y")

	assert.Equal(t, "external change\n", string(b.Bytes()))
}

func TestMouse(t *testing.T) {
	file := createTestFile(t, "base content")

	openFile(file)

	if findBuffer(file) == nil {
		t.Fatalf("Could not find buffer %s", file)
	}

	// buffer:
	// base content
	// the selections need to happen at different locations to avoid a double click
	injectMouse(3, 0, tcell.Button1, tcell.ModNone)
	injectKey(tcell.KeyLeft, 0, tcell.ModNone)
	injectMouse(0, 0, tcell.ButtonNone, tcell.ModNone)
	injectString("secondline")
	// buffer:
	// secondlinebase content
	injectKey(tcell.KeyEnter, rune(tcell.KeyEnter), tcell.ModNone)
	// buffer:
	// secondline
	// base content
	injectMouse(2, 0, tcell.Button1, tcell.ModNone)
	injectMouse(0, 0, tcell.ButtonNone, tcell.ModNone)
	injectKey(tcell.KeyEnter, rune(tcell.KeyEnter), tcell.ModNone)
	// buffer:
	//
	// secondline
	// base content
	injectKey(tcell.KeyUp, 0, tcell.ModNone)
	injectString("firstline")
	// buffer:
	// firstline
	// secondline
	// base content
	injectKey(tcell.KeyCtrlS, rune(tcell.KeyCtrlS), tcell.ModCtrl)

	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}

	assert.Equal(t, "firstline\nsecondline\nbase content\n", string(data))
}

func TestCommandBarHorizontalScroll(t *testing.T) {
	w, h := sim.Size()
	injectKey(tcell.KeyCtrlE, rune(tcell.KeyCtrlE), tcell.ModCtrl)
	defer injectKey(tcell.KeyEscape, 0, tcell.ModNone)

	injectString("a" + strings.Repeat("b", w-1))
	injectKey(tcell.KeyRune, '界', tcell.ModNone)
	action.InfoBar.Display()
	r, _, _, _ := sim.GetContent(w-3, h-1)
	assert.Equal(t, "界", string(r))
	if screen.UseFake() {
		_, _, style, _ := sim.GetContent(w-1, h-1)
		assert.Equal(t, config.DefStyle.Reverse(true), style)
	} else {
		x, y, visible := sim.GetCursor()
		assert.True(t, visible)
		assert.Equal(t, w-1, x)
		assert.Equal(t, h-1, y)
	}

	// Either cell of the wide character must map to the same buffer position.
	for _, x := range []int{w - 3, w - 2} {
		loc := action.InfoBar.LocFromVisual(buffer.Loc{X: x, Y: h - 1})
		assert.Equal(t, w, loc.X)
	}

	injectKey(tcell.KeyHome, 0, tcell.ModNone)
	action.InfoBar.Display()
	r, _, _, _ = sim.GetContent(2, h-1)
	assert.Equal(t, "a", string(r))
}

var srTestStart = `foo
foo
foofoofoo
Ernleȝe foo æðelen
`
var srTest2 = `test_string
test_string
test_stringtest_stringtest_string
Ernleȝe test_string æðelen
`
var srTest3 = `test_foo
test_string
test_footest_stringtest_foo
Ernleȝe test_string æðelen
`

func TestSearchAndReplace(t *testing.T) {
	file := createTestFile(t, srTestStart)

	openFile(file)

	if findBuffer(file) == nil {
		t.Fatalf("Could not find buffer %s", file)
	}

	injectKey(tcell.KeyCtrlE, rune(tcell.KeyCtrlE), tcell.ModCtrl)
	injectString(fmt.Sprintf("replaceall %s %s", "foo", "test_string"))
	injectKey(tcell.KeyEnter, rune(tcell.KeyEnter), tcell.ModNone)

	injectKey(tcell.KeyCtrlS, rune(tcell.KeyCtrlS), tcell.ModCtrl)

	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}

	assert.Equal(t, srTest2, string(data))

	injectKey(tcell.KeyCtrlE, rune(tcell.KeyCtrlE), tcell.ModCtrl)
	injectString(fmt.Sprintf("replace %s %s", "string", "foo"))
	injectKey(tcell.KeyEnter, rune(tcell.KeyEnter), tcell.ModNone)
	injectString("ynyny")
	injectKey(tcell.KeyEscape, 0, tcell.ModNone)

	injectKey(tcell.KeyCtrlS, rune(tcell.KeyCtrlS), tcell.ModCtrl)

	data, err = os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}

	assert.Equal(t, srTest3, string(data))
}

func TestInteractiveReplaceStopsAfterOnePass(t *testing.T) {
	for _, tc := range []struct {
		name, input, command, answers, want string
		anchor, cursor                      int
	}{
		{"skip all", "foo foo", "replace foo bar", "nn", "foo foo", 0, 0},
		{"replacement still matches", "foo foo", "replace foo foobar", "yn", "foobar foo", 0, 0},
		{"wrap once", "foo foo", "replace foo bar", "yn", "foo bar", 1, 1},
		{"grow after wrap", "foo foo foo", "replace foo foobar", "nyy", "foobar foobar foo", 8, 8},
		{"wrap immediately", "foo", "replace foo bar", "n", "foo", 3, 3},
		{"empty matches", "foo\nbar", "replace $ !", "nn", "foo\nbar", 0, 0},
		{"line ends", "foo\nbar", "replace $ !", "yy", "foo!\nbar!", 0, 0},
		{"capture across rows", "a1\na2", "replace '(a)([0-9])' '$2$1'", "ny", "a1\n2a", 0, 0},
		{"all flag", "foo foo", "replace foo foobar -a", "", "foobar foobar", 0, 0},
		{"backward selection", "foo foo foo", "replace foo bar", "ny", "foo bar foo", 7, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file := createTestFile(t, tc.input)
			openFile(file)
			buf := findBuffer(file)
			if buf == nil {
				t.Fatalf("Could not find buffer %s", file)
			}
			defer injectKey(tcell.KeyCtrlS, rune(tcell.KeyCtrlS), tcell.ModCtrl)
			cursor := buf.GetActiveCursor()
			cursor.GotoLoc(buffer.Loc{X: tc.cursor})
			if tc.anchor != tc.cursor {
				cursor.SetSelectionStart(buffer.Loc{X: tc.anchor})
				cursor.SetSelectionEnd(cursor.Loc)
			}
			injectKey(tcell.KeyCtrlE, rune(tcell.KeyCtrlE), tcell.ModCtrl)
			injectString(tc.command)
			injectKey(tcell.KeyEnter, rune(tcell.KeyEnter), tcell.ModNone)
			for _, answer := range tc.answers {
				if !action.InfoBar.HasYN {
					t.Fatal("stopped before visiting every match")
				}
				injectKey(tcell.KeyRune, answer, tcell.ModNone)
			}
			if action.InfoBar.HasYN {
				injectKey(tcell.KeyEscape, 0, tcell.ModNone)
				t.Error("prompted for an already visited match")
			}
			assert.Equal(t, tc.want, string(buf.Bytes()))
		})
	}
}

func TestMultiCursor(t *testing.T) {
	b := buffer.NewBufferFromString("  a\n    b", "", buffer.BTScratch)
	action.MainTab().CurPane().OpenBuffer(b)

	injectKey(tcell.KeyDown, 0, tcell.ModAlt|tcell.ModShift)
	injectKey(tcell.KeyEnd, 0, tcell.ModNone)
	assert.Equal(t, 2, b.NumCursors())

	// A bracketed paste should use the indentation at each cursor.
	sim.PostEventWait(tcell.NewEventPaste("x\ny", ""))
	handleEvent()
	assert.Equal(t, "  ax\n  y\n    bx\n    y", string(b.Bytes()))

	// Replace the last character at both cursors.
	injectKey(tcell.KeyLeft, 0, tcell.ModShift)
	sim.PostEventWait(tcell.NewEventPaste("z", ""))
	handleEvent()
	assert.Equal(t, "  ax\n  z\n    bx\n    z", string(b.Bytes()))
}

func TestSettingsPersistence(t *testing.T) {
	// TODO
}

// more tests (rendering, tabs, plugins)?

func TestSequence(t *testing.T) {
	const start = "texttext2\naaaaa\nloremipsum\nhi\nbbbbbb\nabcde\nppp\n"

	tests := []struct {
		name, content, command, expected string
		column                           int
	}{
		{"default", start, "sequence 6", "text1text2\naaaa2a\nlore3mipsum\nhi4\nbbbb5bb\nabcd6e\nppp\n", 4},
		{"increment", start, "sequence 6 2", "text2text2\naaaa4a\nlore6mipsum\nhi8\nbbbb10bb\nabcd12e\nppp\n", 4},
		{"characters", start, `sequence 6 1 "abcdef"`, "textatext2\naaaaba\nlorecmipsum\nhid\nbbbbebb\nabcdfe\nppp\n", 4},
		{"characters overflow", "\n\n\n\n", "sequence 4 2 abc", "b\naa\nac\nbb\n", 0},
		{"negative", "a\nb\n", "sequence 2 -3", "-3a\n-6b\n", 0},
		{"past the end", "a\nb", "sequence 99", "1a\n2b\n", 0},
		{"wide characters", "abcd\n日本語\n", "sequence 2", "ab1cd\n日2本語\n", 2},
		{"invalid lines", "a\n", "sequence 0", "a\n", 0},
		{"invalid increment", "a\n", "sequence 1 x", "a\n", 0},
		{"empty characters", "a\n", `sequence 1 1 ""`, "a\n", 0},
	}

	for _, softwrap := range []bool{false, true} {
		for _, test := range tests {
			t.Run(fmt.Sprintf("%s softwrap=%v", test.name, softwrap), func(t *testing.T) {
				file := createTestFile(t, test.content)
				openFile(file)
				buf := findBuffer(file)
				if buf == nil {
					t.Fatalf("Could not find buffer %s", file)
				}
				buf.SetOptionNative("softwrap", softwrap)
				before := string(buf.Bytes())

				for i := 0; i < test.column; i++ {
					injectKey(tcell.KeyRight, 0, tcell.ModNone)
				}
				injectKey(tcell.KeyCtrlE, rune(tcell.KeyCtrlE), tcell.ModCtrl)
				injectString(test.command)
				injectKey(tcell.KeyEnter, rune(tcell.KeyEnter), tcell.ModNone)
				filled := string(buf.Bytes())

				// a sequence is undone and redone in one step
				if filled != before {
					buf.UndoOneEvent()
					assert.Equal(t, before, string(buf.Bytes()))
					buf.RedoOneEvent()
					assert.Equal(t, filled, string(buf.Bytes()))
				}

				injectKey(tcell.KeyCtrlS, rune(tcell.KeyCtrlS), tcell.ModCtrl)
				data, err := os.ReadFile(file)
				if err != nil {
					t.Fatal(err)
				}
				assert.Equal(t, test.expected, string(data))
			})
		}
	}
}
