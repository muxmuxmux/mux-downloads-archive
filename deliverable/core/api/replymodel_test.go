package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A tiny fictional static model in the Hugging Face layout, served by a test server in place of
// huggingface.co.
func fakeLMFiles(t *testing.T) map[string][]byte {
	t.Helper()
	vocab := []string{"[PAD]", "[UNK]", "are", "you", "coming", "tonight", "?", "thanks", "so", "much", "!"}
	ids := map[string]int{}
	for i, w := range vocab {
		ids[w] = i
	}
	tok, _ := json.Marshal(map[string]any{
		"normalizer": map[string]any{"type": "BertNormalizer", "clean_text": true, "handle_chinese_chars": true,
			"strip_accents": false, "lowercase": true},
		"model": map[string]any{"type": "WordPiece", "unk_token": "[UNK]", "continuing_subword_prefix": "##",
			"max_input_chars_per_word": 100, "vocab": ids},
	})
	const dim = 3
	hdr, _ := json.Marshal(map[string]any{"embeddings": map[string]any{"dtype": "F32", "shape": []int{len(vocab), dim},
		"data_offsets": []int{0, 4 * len(vocab) * dim}}})
	var st bytes.Buffer
	_ = binary.Write(&st, binary.LittleEndian, uint64(len(hdr)))
	st.Write(hdr)
	for i := range vocab {
		_ = binary.Write(&st, binary.LittleEndian, []float32{float32(i % 3), float32(i % 2), 1})
	}
	return map[string][]byte{"tokenizer.json": tok, "model.safetensors": st.Bytes()}
}

// pinFake points the model at the test server's files for one test.
func pinFake(t *testing.T, c *Core, files map[string][]byte, corrupt bool) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, ok := files[strings.TrimPrefix(r.URL.Path, "/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		if corrupt {
			b = append([]byte{'x'}, b[1:]...)
		}
		_, _ = w.Write(b)
	}))
	t.Cleanup(srv.Close)
	saved := replyLM.files
	t.Cleanup(func() { replyLM.files = saved })
	replyLM.files = nil
	for _, name := range []string{"tokenizer.json", "model.safetensors"} {
		sum := sha256.Sum256(files[name])
		replyLM.files = append(replyLM.files, lmFile{name, int64(len(files[name])), hex.EncodeToString(sum[:])})
	}
	c.lm.mu.Lock()
	c.lm.base, c.lm.client = srv.URL+"/", srv.Client()
	c.lm.mu.Unlock()
}

type lmState struct {
	State string `json:"state"`
	Done  int64  `json:"done"`
	Total int64  `json:"total"`
	Size  int64  `json:"size"`
	Error string `json:"error"`
}

func waitLM(t *testing.T, c *Core, want string) lmState {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	var st struct {
		LM      lmState `json:"language_model"`
		Running bool    `json:"running"`
	}
	for time.Now().Before(deadline) {
		_ = json.Unmarshal(call(t, c, "replies.status", nil), &st)
		if st.LM.State == want && !st.Running {
			return st.LM
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("language model %+v, want %s", st.LM, want)
	return st.LM
}

func vectorModels(t *testing.T, c *Core) string {
	t.Helper()
	rows, err := c.Store.DB.Query(`SELECT model, COUNT(*) FROM most_reply_vector GROUP BY model ORDER BY model`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var m string
		var n int
		_ = rows.Scan(&m, &n)
		out = append(out, fmt.Sprintf("%s=%d", m, n))
	}
	return strings.Join(out, ",")
}

// waitVectors waits until every stored vector came from the named embedder.
func waitVectors(t *testing.T, c *Core, model string) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		got := vectorModels(t, c)
		if !strings.Contains(got, ",") && strings.HasPrefix(got, model+"=") {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("vectors %s, want all %s", got, model)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// The language model (suggested-replies.md "Language model"): off by default; turned on, it is
// downloaded, checked, trimmed and loaded, the vectors are rebuilt with it joined to the lexical
// ones, and turning it off deletes it and goes back.
func TestReplyLanguageModelLifecycle(t *testing.T) {
	clock := time.Date(2026, 6, 10, 12, 0, 0, 0, time.UTC)
	c, _ := newBareCoreWith(t, func() time.Time { return clock }, time.UTC)
	waitReplies(t, c)
	seedReplyHistory(t, c)
	call(t, c, "replies.rebuild", nil)
	waitReplies(t, c)
	if st := waitLM(t, c, lmOff); st.Size != 0 {
		t.Fatalf("off by default: %+v", st)
	}
	if got := vectorModels(t, c); !strings.HasPrefix(got, "lex1=") {
		t.Fatalf("vectors before: %s", got)
	}
	files := fakeLMFiles(t)
	pinFake(t, c, files, false)
	call(t, c, "replies.set", map[string]any{"language_model": true})
	st := waitLM(t, c, lmReady)
	if st.Size == 0 || st.Done != st.Total || st.Error != "" {
		t.Fatalf("ready: %+v", st)
	}
	dir := filepath.Join(c.cfg.DataDir, "models")
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 || entries[0].Name() != replyLM.file {
		t.Fatalf("model folder keeps %v", entries)
	}
	waitVectors(t, c, "lex1*0.70+"+replyLM.name)
	waitReplies(t, c)
	if got := suggestTexts(t, c, map[string]any{"text": "Are you coming tonight?"}); len(got) == 0 {
		t.Fatal("no suggestions with the language model")
	}
	// Off: the file goes and the vectors are lexical again.
	call(t, c, "replies.set", map[string]any{"language_model": false})
	waitLM(t, c, lmOff)
	waitVectors(t, c, "lex1")
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("model folder kept: %v", err)
	}
}

func TestReplyLanguageModelRejectsAWrongFile(t *testing.T) {
	c, _ := newBareCore(t)
	waitReplies(t, c)
	pinFake(t, c, fakeLMFiles(t), true)
	call(t, c, "replies.set", map[string]any{"language_model": true})
	if st := waitLM(t, c, lmFailed); !strings.Contains(st.Error, "pinned hash") {
		t.Fatalf("corrupt download: %+v", st)
	}
	if got := c.replyEmbedder().Name(); got != "lex1" {
		t.Fatalf("embedder while failed: %s", got)
	}
	entries, _ := os.ReadDir(filepath.Join(c.cfg.DataDir, "models"))
	if len(entries) != 0 {
		t.Fatalf("partial files kept: %v", entries)
	}
}

// The pins in the code are the ones deps.lock records.
func TestReplyLanguageModelPinnedInDepsLock(t *testing.T) {
	lock, err := os.ReadFile(filepath.Join("..", "..", "deps.lock"))
	if err != nil {
		t.Fatal(err)
	}
	rev := strings.TrimSuffix(strings.TrimPrefix(replyLM.base, "https://huggingface.co/minishlab/blink-multilingual-64M/resolve/"), "/")
	if !strings.Contains(string(lock), "minishlab/blink-multilingual-64M @ "+rev) {
		t.Fatalf("revision %s not in deps.lock", rev)
	}
	for _, f := range replyLM.files {
		found := false
		for _, line := range strings.Split(string(lock), "\n") {
			fields := strings.Fields(strings.TrimPrefix(line, "#"))
			if len(fields) == 3 && fields[0] == f.name && fields[1] == fmt.Sprint(f.size) && fields[2] == f.sha256 {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s not pinned in deps.lock", f.name)
		}
	}
}
