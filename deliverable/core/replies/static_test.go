package replies

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
)

// fakeStatic writes a tiny static model in the Hugging Face layout: a tokenizer.json and a
// model.safetensors with one float32 "embeddings" tensor.
func fakeStatic(t *testing.T, vocab []string, rows [][]float32, normalizer string) (tok, st []byte) {
	t.Helper()
	ids := map[string]int{}
	for i, w := range vocab {
		ids[w] = i
	}
	spec := map[string]any{
		"normalizer":    json.RawMessage(normalizer),
		"pre_tokenizer": map[string]any{"type": "BertPreTokenizer"},
		"model": map[string]any{"type": "WordPiece", "unk_token": "[UNK]", "continuing_subword_prefix": "##",
			"max_input_chars_per_word": 100, "vocab": ids},
	}
	tok, _ = json.Marshal(spec)
	dim := len(rows[0])
	hdr, _ := json.Marshal(map[string]any{"embeddings": map[string]any{"dtype": "F32", "shape": []int{len(rows), dim},
		"data_offsets": []int{0, 4 * len(rows) * dim}}})
	var b bytes.Buffer
	_ = binary.Write(&b, binary.LittleEndian, uint64(len(hdr)))
	b.Write(hdr)
	for _, r := range rows {
		_ = binary.Write(&b, binary.LittleEndian, r)
	}
	return tok, b.Bytes()
}

const bertNormalizer = `{"type":"BertNormalizer","clean_text":true,"handle_chinese_chars":true,"strip_accents":false,"lowercase":true}`

var fakeVocab = []string{"[PAD]", "[UNK]", "pizza", "dinner", "tonight", "call", "me", "later", "?", "pri", "##deš", "večer",
	"你好", "ok", "##👍"}

var fakeRows = [][]float32{
	{0, 0, 0, 0}, {9, 9, 9, 9},
	{1, 0.1, 0, 0}, {0.9, 0.2, 0, 0}, {0.8, 0, 0.3, 0},
	{0, 1, 0, 0}, {0, 0.8, 0.1, 0}, {0, 0.9, 0, 0.2},
	{0, 0, 0, 1}, {0.7, 0, 0.5, 0}, {0.6, 0, 0.6, 0}, {0.9, 0, 0.4, 0},
	{0, 0, 1, 1}, {0.2, 0.2, 0.2, 0.2}, {0.1, 0.3, 0.1, 0.1},
}

func loadFake(t *testing.T) *StaticModel {
	t.Helper()
	tok, st := fakeStatic(t, fakeVocab, fakeRows, bertNormalizer)
	var out bytes.Buffer
	n, err := ConvertStatic(bytes.NewReader(tok), bytes.NewReader(st), KeepToken, &out)
	if err != nil || n != len(fakeVocab)-3 {
		t.Fatalf("kept %d, %v", n, err)
	}
	m, err := LoadStatic("fake", &out)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestStaticTokenizesLikeWordPiece(t *testing.T) {
	m := loadFake(t)
	for in, want := range map[string]string{
		"Pizza dinner TONIGHT?": "pizza dinner tonight ?",
		"Pridéš večer?":         "[UNK] večer ?", // accents are kept, so "pridéš" is not "pri ##deš"
		"Prideš večer":          "pri ##deš večer",
		"ok👍":                   "ok ##👍",
		"你好 pizza":              "[UNK] [UNK] pizza", // each Chinese character is a word; trimmed away
		"call\tme​ later":       "call me later",
	} {
		if got := strings.Join(m.TokenStrings(in), " "); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	if m.Embed("你好") != nil || m.Embed("  ") != nil {
		t.Fatal("a text with no known token has a vector")
	}
	if m.Name() != "fake" || m.Dim() != 4 || m.Tokens() != len(fakeVocab)-3 {
		t.Fatalf("model: %s %d %d", m.Name(), m.Dim(), m.Tokens())
	}
}

func TestStaticVectorIsTheMeanOfItsTokens(t *testing.T) {
	m := loadFake(t)
	// "," and "unknownword" are not in the vocabulary: they add nothing.
	got := m.Embed("pizza tonight, unknownword")
	want := make([]float64, 4)
	for _, r := range [][]float32{fakeRows[2], fakeRows[4]} {
		for j, x := range r {
			want[j] += float64(x)
		}
	}
	w := normalise(want)
	if d := Dot(got, w); d < 0.999 {
		t.Fatalf("vector %v, want %v (%.4f)", got, w, d)
	}
	near, far := Dot(m.Embed("pizza dinner"), m.Embed("dinner tonight")), Dot(m.Embed("pizza dinner"), m.Embed("call me later"))
	if near <= far || near < 0.9 {
		t.Fatalf("near %.2f, far %.2f", near, far)
	}
}

func TestStaticRejectsOtherTokenizers(t *testing.T) {
	tok, st := fakeStatic(t, fakeVocab, fakeRows, `{"type":"BertNormalizer","lowercase":true,"strip_accents":true}`)
	if _, err := ConvertStatic(bytes.NewReader(tok), bytes.NewReader(st), KeepToken, &bytes.Buffer{}); !errors.Is(err, ErrModelFormat) {
		t.Fatalf("accent-stripping tokenizer: %v", err)
	}
	if _, err := LoadStatic("x", strings.NewReader("not a model")); !errors.Is(err, ErrModelFormat) {
		t.Fatalf("bad file: %v", err)
	}
}

func TestKeepToken(t *testing.T) {
	for tok, want := range map[string]bool{
		"pizza": true, "##deš": true, "večer": true, "дела": true, "##👍": true, "!": true,
		"你好": false, "مرحبا": false, "[UNK]": false, "[PAD]": false, "##": false,
	} {
		if KeepToken(tok) != want {
			t.Errorf("%q: %v", tok, !want)
		}
	}
}

func TestMixWeighsBothSimilarities(t *testing.T) {
	m := loadFake(t)
	x := Mix{A: Lexical{}, B: m, Weight: 0.7}
	a, b := "pizza dinner tonight", "dinner tonight pizza place"
	want := 0.7*Dot(Lexical{}.Embed(a), Lexical{}.Embed(b)) + 0.3*Dot(m.Embed(a), m.Embed(b))
	if got := Dot(x.Embed(a), x.Embed(b)); math.Abs(got-want) > 1e-4 {
		t.Fatalf("mixed %.4f, want %.4f", got, want)
	}
	if d := Dot(x.Embed(a), x.Embed(a)); math.Abs(d-1) > 1e-4 {
		t.Fatalf("not unit length: %.4f", d)
	}
	if x.Dim() != LexDim+4 || !strings.Contains(x.Name(), "lex1*0.70+fake") {
		t.Fatalf("mix: %d %s", x.Dim(), x.Name())
	}
	// A text only the lexical side knows keeps its part.
	if v := x.Embed("zzz"); len(v) != LexDim+4 {
		t.Fatalf("lexical-only text: %d", len(v))
	}
}
