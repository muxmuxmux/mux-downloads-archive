package replies

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strings"
	"unicode"
	"unsafe"
)

// The language model (suggested-replies.md "Language model"): a static multilingual embedding
// table. A text is normalised and split into WordPiece tokens the way the model's tokenizer does
// (BERT normaliser, lower case, accents kept; BERT pre-tokenizer; WordPiece with "##"), and its
// vector is the mean of its tokens' rows, normalised. No ML runtime: a table lookup and a sum.
// The device keeps a trimmed copy: the Latin, Cyrillic and symbol tokens, each row as int8 with a
// scale.

// StaticModel is a loaded static embedding table.
type StaticModel struct {
	name   string
	dim    int
	vocab  map[string]int32
	scales []float32
	rows   []int8
}

// maxWordChars is the WordPiece limit: a longer word is unknown.
const maxWordChars = 100

// staticMagic opens the trimmed file.
const staticMagic = "MOSTSE1\n"

// Name names the model and its file layout, as stored with each vector.
func (m *StaticModel) Name() string { return m.name }

// Dim is the vector size.
func (m *StaticModel) Dim() int { return m.dim }

// Tokens is how many tokens the table holds.
func (m *StaticModel) Tokens() int { return len(m.scales) }

// Embed is the normalised mean of the text's known tokens' rows; nil when none is known.
func (m *StaticModel) Embed(text string) Vector {
	ids := m.ids(text)
	if len(ids) == 0 {
		return nil
	}
	sum := make([]float64, m.dim)
	for _, id := range ids {
		row := m.rows[int(id)*m.dim : (int(id)+1)*m.dim]
		s := float64(m.scales[id])
		for j, x := range row {
			sum[j] += float64(x) * s
		}
	}
	return normalise(sum)
}

// ids are the table rows of the text's tokens; an unknown word adds none.
func (m *StaticModel) ids(text string) []int32 {
	var out []int32
	for _, w := range PreTokenize(text) {
		out = append(out, m.wordPiece(w)...)
	}
	return out
}

// TokenStrings are the text's WordPiece tokens ("[UNK]" for an unknown word), for tests.
func (m *StaticModel) TokenStrings(text string) []string {
	byID := make([]string, len(m.scales))
	for t, id := range m.vocab {
		byID[id] = t
	}
	var out []string
	for _, w := range PreTokenize(text) {
		ids := m.wordPiece(w)
		if ids == nil {
			out = append(out, "[UNK]")
		}
		for _, id := range ids {
			out = append(out, byID[id])
		}
	}
	return out
}

// wordPiece splits one word greedily, longest piece first; nil when any part is unknown.
func (m *StaticModel) wordPiece(word string) []int32 {
	r := []rune(word)
	if len(r) > maxWordChars {
		return nil
	}
	var out []int32
	for start := 0; start < len(r); {
		end := len(r)
		found := int32(-1)
		for ; end > start; end-- {
			piece := string(r[start:end])
			if start > 0 {
				piece = "##" + piece
			}
			if id, ok := m.vocab[piece]; ok {
				found = id
				break
			}
		}
		if found < 0 {
			return nil
		}
		out = append(out, found)
		start = end
	}
	return out
}

// PreTokenize normalises a text like the BERT normaliser (control characters dropped, white space
// as a space, Chinese characters spaced, lower case, accents kept) and splits it like the BERT
// pre-tokenizer (on white space, each punctuation mark on its own), then into pieces of at most
// 100 characters.
func PreTokenize(text string) []string {
	var b strings.Builder
	for _, r := range text {
		switch {
		case r == 0 || r == 0xFFFD:
		case r == '\t' || r == '\n' || r == '\r' || unicode.Is(unicode.Zs, r):
			b.WriteRune(' ')
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
		case isChineseChar(r):
			b.WriteRune(' ')
			b.WriteRune(r)
			b.WriteRune(' ')
		default:
			b.WriteString(strings.ToLower(string(r)))
		}
	}
	var out []string
	add := func(w []rune) {
		for len(w) > maxWordChars {
			out = append(out, string(w[:maxWordChars]))
			w = w[maxWordChars:]
		}
		if len(w) > 0 {
			out = append(out, string(w))
		}
	}
	for _, f := range strings.Fields(b.String()) {
		var cur []rune
		for _, r := range f {
			if isBertPunct(r) {
				add(cur)
				cur = nil
				add([]rune{r})
				continue
			}
			cur = append(cur, r)
		}
		add(cur)
	}
	return out
}

func isBertPunct(r rune) bool {
	if (r >= 33 && r <= 47) || (r >= 58 && r <= 64) || (r >= 91 && r <= 96) || (r >= 123 && r <= 126) {
		return true
	}
	return unicode.IsPunct(r)
}

func isChineseChar(r rune) bool {
	return (r >= 0x4E00 && r <= 0x9FFF) || (r >= 0x3400 && r <= 0x4DBF) || (r >= 0x20000 && r <= 0x2A6DF) ||
		(r >= 0x2A700 && r <= 0x2B73F) || (r >= 0x2B740 && r <= 0x2B81F) || (r >= 0x2B820 && r <= 0x2CEAF) ||
		(r >= 0xF900 && r <= 0xFAFF) || (r >= 0x2F800 && r <= 0x2FA1F)
}

// KeepToken says whether the trimmed table keeps a token: one written only in Latin (with its
// extensions), Cyrillic, symbols, emoji and punctuation.
func KeepToken(tok string) bool {
	s := strings.TrimPrefix(tok, "##")
	if s == "" || strings.HasPrefix(tok, "[") && strings.HasSuffix(tok, "]") {
		return false
	}
	for _, r := range s {
		switch {
		case r < 0x250, r >= 0x400 && r < 0x530, r >= 0x1E00 && r < 0x1F00, r >= 0x1F000:
		case unicode.IsSymbol(r), unicode.IsPunct(r):
		default:
			return false
		}
	}
	return true
}

// tokenizerSpec is the part of a Hugging Face tokenizer.json the converter checks and reads.
type tokenizerSpec struct {
	Normalizer struct {
		Type         string `json:"type"`
		Lowercase    bool   `json:"lowercase"`
		StripAccents *bool  `json:"strip_accents"`
	} `json:"normalizer"`
	Model struct {
		Type                    string           `json:"type"`
		UnkToken                string           `json:"unk_token"`
		ContinuingSubwordPrefix string           `json:"continuing_subword_prefix"`
		MaxInputCharsPerWord    int              `json:"max_input_chars_per_word"`
		Vocab                   map[string]int32 `json:"vocab"`
	} `json:"model"`
}

// safetensorsHeader describes the one tensor of the table.
type safetensorsTensor struct {
	Dtype       string  `json:"dtype"`
	Shape       []int   `json:"shape"`
	DataOffsets []int64 `json:"data_offsets"`
}

// ErrModelFormat is a model file that is not the expected static table.
var ErrModelFormat = errors.New("not a supported static embedding model")

// ConvertStatic reads a Hugging Face static model (its tokenizer.json and model.safetensors, one
// float32 "embeddings" tensor) and writes the trimmed int8 table of the tokens keep accepts. It
// answers how many tokens it kept.
func ConvertStatic(tokenizerJSON io.Reader, safetensors io.Reader, keep func(string) bool, w io.Writer) (int, error) {
	var spec tokenizerSpec
	if err := json.NewDecoder(tokenizerJSON).Decode(&spec); err != nil {
		return 0, fmt.Errorf("tokenizer: %w", err)
	}
	if spec.Normalizer.Type != "BertNormalizer" || !spec.Normalizer.Lowercase || spec.Normalizer.StripAccents == nil ||
		*spec.Normalizer.StripAccents || spec.Model.Type != "WordPiece" || spec.Model.ContinuingSubwordPrefix != "##" ||
		spec.Model.MaxInputCharsPerWord != maxWordChars {
		return 0, ErrModelFormat
	}
	br := bufio.NewReaderSize(safetensors, 1<<20)
	var hlen uint64
	if err := binary.Read(br, binary.LittleEndian, &hlen); err != nil || hlen > 1<<20 {
		return 0, ErrModelFormat
	}
	hdr := make([]byte, hlen)
	if _, err := io.ReadFull(br, hdr); err != nil {
		return 0, err
	}
	var tensors map[string]json.RawMessage
	if err := json.Unmarshal(hdr, &tensors); err != nil {
		return 0, ErrModelFormat
	}
	var t safetensorsTensor
	if err := json.Unmarshal(tensors["embeddings"], &t); err != nil || t.Dtype != "F32" || len(t.Shape) != 2 ||
		t.DataOffsets[0] != 0 {
		return 0, ErrModelFormat
	}
	n, dim := t.Shape[0], t.Shape[1]
	type kept struct {
		tok string
		id  int32
	}
	var toks []kept
	for tok, id := range spec.Model.Vocab {
		if int(id) < n && keep(tok) {
			toks = append(toks, kept{tok, id})
		}
	}
	sort.Slice(toks, func(i, j int) bool { return toks[i].id < toks[j].id })
	scales := make([]float32, len(toks))
	rows := make([]int8, len(toks)*dim)
	buf := make([]byte, 4*dim)
	row := make([]float32, dim)
	next := 0
	for id := 0; id < n && next < len(toks); id++ {
		if _, err := io.ReadFull(br, buf); err != nil {
			return 0, err
		}
		if int32(id) != toks[next].id {
			continue
		}
		var mx float32
		for j := range row {
			row[j] = math.Float32frombits(binary.LittleEndian.Uint32(buf[4*j:]))
			mx = float32(math.Max(float64(mx), math.Abs(float64(row[j]))))
		}
		s := mx / 127
		if s == 0 {
			s = 1
		}
		scales[next] = s
		for j, x := range row {
			rows[next*dim+j] = int8(math.Round(float64(x / s)))
		}
		next++
	}
	bw := bufio.NewWriter(w)
	_, _ = bw.WriteString(staticMagic)
	_ = binary.Write(bw, binary.LittleEndian, uint32(dim))
	_ = binary.Write(bw, binary.LittleEndian, uint32(len(toks)))
	for _, k := range toks {
		_ = binary.Write(bw, binary.LittleEndian, uint16(len(k.tok)))
		_, _ = bw.WriteString(k.tok)
	}
	_ = binary.Write(bw, binary.LittleEndian, scales)
	for _, x := range rows {
		_ = bw.WriteByte(byte(x))
	}
	return len(toks), bw.Flush()
}

// LoadStatic reads a trimmed table written by ConvertStatic; name names it in the stored vectors.
func LoadStatic(name string, r io.Reader) (*StaticModel, error) {
	br := bufio.NewReaderSize(r, 1<<20)
	magic := make([]byte, len(staticMagic))
	if _, err := io.ReadFull(br, magic); err != nil || string(magic) != staticMagic {
		return nil, ErrModelFormat
	}
	var dim, count uint32
	if err := binary.Read(br, binary.LittleEndian, &dim); err != nil {
		return nil, err
	}
	if err := binary.Read(br, binary.LittleEndian, &count); err != nil {
		return nil, err
	}
	if dim == 0 || dim > 4096 || count > 1<<22 {
		return nil, ErrModelFormat
	}
	m := &StaticModel{name: name, dim: int(dim), vocab: make(map[string]int32, count)}
	for i := uint32(0); i < count; i++ {
		var l uint16
		if err := binary.Read(br, binary.LittleEndian, &l); err != nil {
			return nil, err
		}
		b := make([]byte, l)
		if _, err := io.ReadFull(br, b); err != nil {
			return nil, err
		}
		m.vocab[string(b)] = int32(i)
	}
	m.scales = make([]float32, count)
	if err := binary.Read(br, binary.LittleEndian, m.scales); err != nil {
		return nil, err
	}
	raw := make([]byte, int(count)*int(dim))
	if _, err := io.ReadFull(br, raw); err != nil {
		return nil, err
	}
	// The bytes are the int8 rows: no second copy of the table.
	m.rows = unsafe.Slice((*int8)(unsafe.Pointer(unsafe.SliceData(raw))), len(raw))
	return m, nil
}
