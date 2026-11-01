package gradationair

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func sourceFixture(t *testing.T, source string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test_android.py")
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}
func TestASTMigrationConvertsRealSDKOperationsWithoutExecutingPython(t *testing.T) {
	sentinel := filepath.Join(t.TempDir(), "must-not-exist")
	source := "open(" + strconv.Quote(sentinel) + ", 'w').write('executed')\n\ndef test_text():\n    pytest.driver.close_app()\n    pytest.driver.launch_app()\n    helper.find('热门').click()\n    assert helper.find('已加载').is_displayed()\n"
	path := sourceFixture(t, source)
	directory := filepath.Join(t.TempDir(), "import")
	report, err := Convert(context.Background(), Options{Sources: []string{path}, Destination: directory})
	if err != nil || !report.ReviewRequired {
		t.Fatal(report, err)
	}
	if _, err := os.Stat(sentinel); !os.IsNotExist(err) {
		t.Fatal("legacy module executed", err)
	}
	body, err := os.ReadFile(filepath.Join(directory, "test_android.vilox.ts"))
	if err != nil {
		t.Fatal(err)
	}
	for _, piece := range []string{"context.app.terminate()", "context.app.launch()", "context.app.getByText(\"热门\", {exact:true}).tap()", ".toBeVisible()", "\"platforms\":[\"android\"]"} {
		if !strings.Contains(string(body), piece) {
			t.Fatal(piece, string(body))
		}
	}
}
func TestASTMigrationPreservesUncertainStepsAndExactFinalJSON(t *testing.T) {
	source := "@pytest.mark.parametrize('x',[1,2])\ndef test_曝光(before_each):\n    helper.find('热门').click()\n    time.sleep(3)\n    helper.滑动(.5,.8,.5,.5)\n    actual = [x for x in wises if x['ad_cb'] == test_identifier]\n    assert len(actual) == 1\n"
	path := sourceFixture(t, source)
	data := t.TempDir()
	original := []byte("{\n  \"data\": [1, 2], \"title\": \"原字节\"\n}\n")
	if err := os.WriteFile(filepath.Join(data, "test_曝光.json"), original, 0600); err != nil {
		t.Fatal(err)
	}
	directory := filepath.Join(t.TempDir(), "import")
	report, err := Convert(context.Background(), Options{Sources: []string{path}, Destination: directory, DataDirectory: data})
	if err != nil || !report.ReviewRequired {
		t.Fatal(report, err)
	}
	codes := map[string]bool{}
	for _, d := range report.Files[0].Diagnostics {
		codes[d.Code] = true
		if d.File != path || d.Line < 1 || d.Column < 1 || d.Source == "" {
			t.Fatal(d)
		}
	}
	for _, code := range []string{"FIXTURE_MAPPING_REQUIRED", "DECORATOR_MAPPING_REQUIRED", "WAIT_CONDITION_REQUIRED", "TARGET_REVIEW_REQUIRED", "EXPRESSION_MAPPING_REQUIRED", "ASSERTION_MAPPING_REQUIRED"} {
		if !codes[code] {
			t.Fatal(code, report)
		}
	}
	body, _ := os.ReadFile(filepath.Join(directory, report.Files[0].Output))
	if !strings.Contains(string(body), "throw new Error(\"MIGRATION_REVIEW_REQUIRED") || !strings.Contains(string(body), ".tap()") {
		t.Fatal(string(body))
	}
	preserved, _ := os.ReadFile(filepath.Join(directory, report.Assets[0].Path))
	sum := sha256.Sum256(original)
	if string(preserved) != string(original) || report.Assets[0].SHA256 != hex.EncodeToString(sum[:]) || len(report.Assets[0].TestCandidates) != 1 {
		t.Fatal(report.Assets)
	}
	if _, err := Convert(context.Background(), Options{Sources: []string{path}, Destination: directory}); err == nil {
		t.Fatal("overwrote existing import")
	}
	var disk Report
	body, _ = os.ReadFile(filepath.Join(directory, "migration.json"))
	if json.Unmarshal(body, &disk) != nil || !disk.ReviewRequired {
		t.Fatal(string(body))
	}
}

func TestASTMigrationMergesOnlyIdenticalPlatformFlows(t *testing.T) {
	root := t.TempDir()
	paths := []string{}
	for _, platform := range []string{"android", "ios"} {
		path := filepath.Join(root, "test_"+platform+".py")
		source := "def test_same():\n    pytest.driver.launch_app()\n    assert 1 == 1\n"
		if err := os.WriteFile(path, []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
	}
	destination := filepath.Join(root, "converted")
	report, err := Convert(context.Background(), Options{Sources: paths, Destination: destination})
	if err != nil || report.ReviewRequired {
		t.Fatal(report, err)
	}
	joined := ""
	for _, file := range report.Files {
		body, _ := os.ReadFile(filepath.Join(destination, file.Output))
		joined += string(body)
	}
	if strings.Count(joined, "test(\"test_same\"") != 1 || !strings.Contains(joined, "\"platforms\":[\"android\",\"ios\"]") {
		t.Fatal(joined)
	}
	// Same Python spelling with different proven effects cannot silently merge.
	if err := os.WriteFile(paths[1], []byte("def test_same():\n    helper.find('另一入口').click()\n"), 0600); err != nil {
		t.Fatal(err)
	}
	destination = filepath.Join(root, "variants")
	report, err = Convert(context.Background(), Options{Sources: paths, Destination: destination})
	if err != nil {
		t.Fatal(err)
	}
	joined = ""
	for _, file := range report.Files {
		body, _ := os.ReadFile(filepath.Join(destination, file.Output))
		joined += string(body)
	}
	if strings.Count(joined, "test(\"test_same [") != 2 {
		t.Fatal(joined)
	}
}
func TestASTMigrationDoesNotChangePythonEqualityOrDiscardSkip(t *testing.T) {
	source := "@pytest.mark.skip\ndef test_semantics():\n    assert True == 1\n    assert (1,2) == [1,2]\n    large = 9007199254740993\n"
	report, err := Convert(context.Background(), Options{Sources: []string{sourceFixture(t, source)}, Destination: filepath.Join(t.TempDir(), "import")})
	if err != nil || !report.ReviewRequired {
		t.Fatal(report, err)
	}
	if len(report.Files[0].Diagnostics) < 4 {
		t.Fatal(report)
	}
}

func TestASTMigrationReplacesSleepOnlyWithProvenAutoWait(t *testing.T) {
	source := "def test_wait():\n    time.sleep(3)\n    assert helper.find('完成').is_displayed()\n"
	destination := filepath.Join(t.TempDir(), "import")
	report, err := Convert(context.Background(), Options{Sources: []string{sourceFixture(t, source)}, Destination: destination})
	if err != nil || report.ReviewRequired {
		t.Fatal(report, err)
	}
	if len(report.Files[0].Diagnostics) != 1 || report.Files[0].Diagnostics[0].Code != "SLEEP_REPLACED_BY_ASSERTION" {
		t.Fatal(report)
	}
	body, _ := os.ReadFile(filepath.Join(destination, report.Files[0].Output))
	if strings.Contains(string(body), "sleep") || !strings.Contains(string(body), ".toBeVisible()") || !strings.Contains(string(body), "\"requires\":{\"migration-3\":\"ui\"}") {
		t.Fatal(string(body))
	}
}
func TestASTMigrationRejectsRecursiveDataDestination(t *testing.T) {
	root := t.TempDir()
	destination := filepath.Join(root, "import")
	_, err := Convert(context.Background(), Options{Sources: []string{sourceFixture(t, "def test_one():\n    assert 1 == 1\n")}, Destination: destination, DataDirectory: root})
	if err == nil {
		t.Fatal("recursive import accepted")
	}
	if _, err := os.Stat(destination); !os.IsNotExist(err) {
		t.Fatal("invalid import left output", err)
	}
}

func TestASTMigrationRetainsAutomaticPytestSetupAndDynamicArguments(t *testing.T) {
	source := "@pytest.fixture(autouse=True)\ndef environment():\n    dangerous_setup()\n\ndef test_one(*args, **kwargs):\n    pytest.driver.launch_app()\n    assert 1 == 1\n"
	report, err := Convert(context.Background(), Options{Sources: []string{sourceFixture(t, source)}, Destination: filepath.Join(t.TempDir(), "import")})
	if err != nil || !report.ReviewRequired || !report.Files[0].Tests[0].ReviewRequired {
		t.Fatal(report, err)
	}
	codes := map[string]bool{}
	for _, d := range report.Files[0].Diagnostics {
		codes[d.Code] = true
	}
	if !codes["AUTOMATIC_FIXTURE_MAPPING_REQUIRED"] || !codes["FIXTURE_MAPPING_REQUIRED"] {
		t.Fatal(report)
	}
}

func TestASTMigrationDoesNotSilentlyDiscardAncestorConftest(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "test_android.py")
	if err := os.WriteFile(source, []byte("def test_one():\n    pytest.driver.launch_app()\n    assert 1 == 1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	conftest := filepath.Join(root, "conftest.py")
	if err := os.WriteFile(conftest, []byte("raise RuntimeError('must never execute')\n"), 0600); err != nil {
		t.Fatal(err)
	}
	report, err := Convert(context.Background(), Options{Sources: []string{source}, Destination: filepath.Join(root, "import")})
	if err != nil || !report.ReviewRequired || !report.Files[0].Tests[0].ReviewRequired {
		t.Fatal(report, err)
	}
	if report.Files[0].Diagnostics[0].Code != "PYTEST_CONTEXT_REVIEW_REQUIRED" || report.Files[0].Diagnostics[0].File != conftest {
		t.Fatal(report)
	}
}
