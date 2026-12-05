// Behavior tests for board JSON persistence, validation, hit testing, and arrow bindings.
package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestLoadingAndSavingKeepsUnknownFields(t *testing.T) {
	const input = `{
  "type": "excalidraw",
  "version": 2,
  "source": "https://excalidraw.com",
  "elements": [
    {
      "id": "box1",
      "type": "rectangle",
      "x": 10,
      "y": 20,
      "width": 100,
      "height": 50,
      "strokeColor": "#e03131",
      "backgroundColor": "#ffc9c9",
      "fillStyle": "hachure",
      "strokeStyle": "dashed",
      "roughness": 2,
      "customData": {"owner": "human", "priority": 3},
      "groupIds": ["g1"]
    },
    {
      "id": "deleted1",
      "type": "ellipse",
      "x": 5,
      "y": 5,
      "width": 20,
      "height": 20,
      "isDeleted": true,
      "customDeletedMeta": "preserve-me"
    },
    {
      "id": "embed1",
      "type": "embeddable",
      "x": 300,
      "y": 120,
      "width": 80,
      "height": 60,
      "link": "https://example.com"
    }
  ],
  "appState": {"viewBackgroundColor": "#fafafa", "gridSize": 20},
  "files": {"f1": {"mimeType": "image/png", "id": "f1", "dataURL": "data:image/png;base64,AAAA"}}
}`

	board, err := ParseBoard([]byte(input))
	if err != nil {
		t.Fatalf("ParseBoard failed: %v", err)
	}
	if got := board.ActiveCount(); got != 2 {
		t.Fatalf("ActiveCount = %d, want 2 (deleted element skipped)", got)
	}
	if len(board.Elements) != 3 {
		t.Fatalf("Elements len = %d, want 3 (deleted element preserved)", len(board.Elements))
	}

	board.Elements[0].X += 15
	board.Elements = append(board.Elements, NewElement("diamond", 50, 60, DefaultInk))

	tmpDir := t.TempDir()
	path := filepath.Join(tmpDir, "board.excalidraw")
	if err := os.WriteFile(path, []byte(input), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := board.Save(path); err != nil {
		t.Fatalf("Save: %v", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("Save changed permissions to %o, want 0600", info.Mode().Perm())
	}

	savedBytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(savedBytes, &doc); err != nil {
		t.Fatalf("saved JSON invalid: %v", err)
	}

	elems := doc["elements"].([]any)
	if len(elems) != 4 {
		t.Fatalf("saved elements len = %d, want 4", len(elems))
	}
	box := elems[0].(map[string]any)
	if box["x"].(float64) != 25 {
		t.Fatalf("box x = %v, want 25", box["x"])
	}
	if box["roughness"].(float64) != 2 {
		t.Fatalf("box roughness = %v, want 2", box["roughness"])
	}
	custom := box["customData"].(map[string]any)
	if custom["owner"] != "human" || custom["priority"].(float64) != 3 {
		t.Fatalf("customData lost: %#v", custom)
	}

	deleted := elems[1].(map[string]any)
	if deleted["isDeleted"] != true || deleted["customDeletedMeta"] != "preserve-me" {
		t.Fatalf("deleted element not preserved: %#v", deleted)
	}

	embed := elems[2].(map[string]any)
	if embed["type"] != "embeddable" || embed["link"] != "https://example.com" {
		t.Fatalf("unknown element type not preserved: %#v", embed)
	}

	created := elems[3].(map[string]any)
	for _, required := range []string{"id", "type", "version", "versionNonce", "seed", "roughness", "opacity", "isDeleted"} {
		if _, ok := created[required]; !ok {
			t.Fatalf("new element missing %q: %#v", required, created)
		}
	}

	appState := doc["appState"].(map[string]any)
	if appState["viewBackgroundColor"] != "#fafafa" || appState["gridSize"].(float64) != 20 {
		t.Fatalf("appState not preserved: %#v", appState)
	}
	files := doc["files"].(map[string]any)
	if _, ok := files["f1"]; !ok {
		t.Fatalf("files not preserved: %#v", files)
	}
}

func TestFileWithElementsOnlyParsesAndEmptyOrBrokenFileIsRefused(t *testing.T) {
	board, err := ParseBoard([]byte(`{"elements": [{"id": "a", "type": "rectangle", "x": 1, "y": 2, "width": 30, "height": 40}]}`))
	if err != nil {
		t.Fatalf("elements-only board failed to parse: %v", err)
	}
	if len(board.Elements) != 1 || board.Elements[0].ID != "a" {
		t.Fatalf("unexpected elements: %+v", board.Elements)
	}

	if _, err := ParseBoard([]byte("   \n\t  ")); !errors.Is(err, ErrEmptyFile) {
		t.Fatalf("empty input err = %v, want ErrEmptyFile", err)
	}

	badInputs := []string{
		`{broken json`,
		`[]`,
		`{}`,
		`{"type": "other", "elements": []}`,
		`{"type": "excalidraw", "elements": "not-an-array"}`,
		`{"elements": [{"id": "no-type", "x": 0, "y": 0}]}`,
	}
	for _, bad := range badInputs {
		if _, err := ParseBoard([]byte(bad)); err == nil {
			t.Fatalf("expected error for broken input %q, got nil", bad)
		}
	}
}

func TestHitTestingForShapesAndLines(t *testing.T) {
	board := NewBoard()

	rect := NewElement("rectangle", 10, 10, DefaultInk)
	rect.ID = "rect"
	rect.Width = 100
	rect.Height = 60

	diamond := NewElement("diamond", 200, 10, DefaultInk)
	diamond.ID = "diamond"
	diamond.Width = 100
	diamond.Height = 100

	ellipse := NewElement("ellipse", 350, 10, DefaultInk)
	ellipse.ID = "ellipse"
	ellipse.Width = 100
	ellipse.Height = 100

	line := NewElement("line", 10, 150, DefaultInk)
	line.ID = "line"
	line.Points = []Point{{X: 0, Y: 0}, {X: 100, Y: 100}}

	label := NewElement("text", 40, 30, DefaultInk)
	label.ID = "label"
	label.Text = "Inside"
	label.ContainerID = "rect"

	deleted := NewElement("rectangle", 10, 10, DefaultInk)
	deleted.ID = "deleted"
	deleted.Width = 100
	deleted.Height = 60
	deleted.IsDeleted = true

	board.Elements = []Element{rect, diamond, ellipse, line, label, deleted}

	if idx := board.Hit(Point{X: 50, Y: 35}, 4); idx != 0 {
		t.Fatalf("hitting rect center (with bound label) returned %d, want 0", idx)
	}
	if rect.Hit(Point{X: 130, Y: 35}, 4) {
		t.Fatalf("point far outside rect should not hit")
	}

	if !diamond.Hit(Point{X: 250, Y: 60}, 2) {
		t.Fatalf("diamond center should hit")
	}
	if diamond.Hit(Point{X: 205, Y: 15}, 2) {
		t.Fatalf("diamond bounding-box corner outside polygon should not hit")
	}

	if !ellipse.Hit(Point{X: 400, Y: 60}, 2) {
		t.Fatalf("ellipse center should hit")
	}
	if ellipse.Hit(Point{X: 352, Y: 12}, 2) {
		t.Fatalf("ellipse bounding-box corner outside curve should not hit")
	}

	if !line.Hit(Point{X: 60, Y: 202}, 5) {
		t.Fatalf("point near diagonal line segment should hit")
	}
	if line.Hit(Point{X: 100, Y: 160}, 5) {
		t.Fatalf("point inside line bounding box but far from segment should not hit")
	}
}

func TestBoundArrowsFollowMovedAndResizedShapes(t *testing.T) {
	board := NewBoard()

	boxA := NewElement("rectangle", 0, 0, DefaultInk)
	boxA.ID = "boxA"
	boxA.Width = 100
	boxA.Height = 60

	boxB := NewElement("rectangle", 300, 0, DefaultInk)
	boxB.ID = "boxB"
	boxB.Width = 100
	boxB.Height = 60

	arrow := NewElement("arrow", 98, 30, DefaultInk)
	arrow.ID = "arr"
	arrow.Points = []Point{{X: 0, Y: 0}, {X: 204, Y: 0}}

	board.Elements = []Element{boxA, boxB, arrow}
	board.AttachArrowEnds(2, 12)

	arr := board.Elements[2]
	if arr.StartBinding == nil || arr.StartBinding.ElementID != "boxA" {
		t.Fatalf("expected start bound to boxA, got %+v", arr.StartBinding)
	}
	if arr.EndBinding == nil || arr.EndBinding.ElementID != "boxB" {
		t.Fatalf("expected end bound to boxB, got %+v", arr.EndBinding)
	}
	if len(board.Elements[0].BoundElements) != 1 || board.Elements[0].BoundElements[0].ID != "arr" {
		t.Fatalf("boxA boundElements missing arrow: %+v", board.Elements[0].BoundElements)
	}
	if len(board.Elements[1].BoundElements) != 1 || board.Elements[1].BoundElements[0].ID != "arr" {
		t.Fatalf("boxB boundElements missing arrow: %+v", board.Elements[1].BoundElements)
	}

	// Move boxB down and right; arrow end must follow boxB while start stays near boxA.
	board.Elements[1].X += 100
	board.Elements[1].Y += 120
	board.FollowBoundArrows(map[string]bool{"boxB": true})

	ptsAfterMove := board.Elements[2].WorldPoints()
	if ptsAfterMove[0].Distance(Point{X: 100, Y: 30}) > 20 {
		t.Fatalf("arrow start drifted away from boxA: %+v", ptsAfterMove[0])
	}
	if ptsAfterMove[1].X < 390 || ptsAfterMove[1].Y < 110 {
		t.Fatalf("arrow end did not follow moved boxB: %+v", ptsAfterMove[1])
	}

	// Resize boxA wider; arrow start must move with boxA's right edge.
	oldStartX := ptsAfterMove[0].X
	board.Elements[0].Width = 180
	board.FollowBoundArrows(map[string]bool{"boxA": true})

	ptsAfterResize := board.Elements[2].WorldPoints()
	if ptsAfterResize[0].X <= oldStartX+50 {
		t.Fatalf("arrow start X = %.1f, expected shift right from %.1f after resize", ptsAfterResize[0].X, oldStartX)
	}
}
