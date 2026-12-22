//go:build eif

package embedding

import (
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestEIFLoad_RejectsMalformedAndCorruptGGUF(t *testing.T) {
	dir := t.TempDir()

	// 1. Bad magic (> 64 bytes so it enters magic check and calls eif_bert_free).
	badMagic := filepath.Join(dir, "bad.gguf")
	if err := os.WriteFile(badMagic, make([]byte, 128), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := GetOrLoadEIF(badMagic); err == nil {
		t.Fatal("expected error for bad magic")
	}

	// 2. Truncated GGUF with huge ndims (previously overflowed tdescs[t].ne[4]).
	buf := make([]byte, 128)
	binary.LittleEndian.PutUint32(buf[0:4], 0x46554747) // GGUF magic
	binary.LittleEndian.PutUint32(buf[4:8], 3)          // version
	binary.LittleEndian.PutUint64(buf[8:16], 1)         // n_tensors
	binary.LittleEndian.PutUint64(buf[16:24], 0)        // n_kv
	// Tensor name len = 1, name = "a", ndims = 99
	binary.LittleEndian.PutUint64(buf[24:32], 1)
	buf[32] = 'a'
	binary.LittleEndian.PutUint32(buf[33:37], 99)
	badNdims := filepath.Join(dir, "ndims.gguf")
	if err := os.WriteFile(badNdims, buf, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := GetOrLoadEIF(badNdims); err == nil {
		t.Fatal("expected error for corrupt ndims GGUF")
	}
}

// ggufHeader writes the fixed part of a GGUF file.
func ggufHeader(tensors, kvs uint64) []byte {
	b := binary.LittleEndian.AppendUint32(nil, 0x46554747)
	b = binary.LittleEndian.AppendUint32(b, 3)
	b = binary.LittleEndian.AppendUint64(b, tensors)
	return binary.LittleEndian.AppendUint64(b, kvs)
}

func ggufString(b []byte, s string) []byte {
	return append(binary.LittleEndian.AppendUint64(b, uint64(len(s))), s...)
}

// A metadata value that runs past the end of the file must fail the load. The
// string array used to send the reader to an arbitrary address (SIGSEGV, which
// takes the whole process down).
func TestEIFLoad_RejectsMetadataPastEndOfFile(t *testing.T) {
	strArray := ggufString(ggufHeader(0, 1), "x.list")
	strArray = binary.LittleEndian.AppendUint32(strArray, 9) // array
	strArray = binary.LittleEndian.AppendUint32(strArray, 8) // of strings
	strArray = binary.LittleEndian.AppendUint64(strArray, 2)
	strArray = binary.LittleEndian.AppendUint64(strArray, 1<<40) // first length

	intArray := ggufString(ggufHeader(0, 1), "x.list")
	intArray = binary.LittleEndian.AppendUint32(intArray, 9)
	intArray = binary.LittleEndian.AppendUint32(intArray, 10) // of uint64
	intArray = binary.LittleEndian.AppendUint64(intArray, 1<<61+1)

	for name, b := range map[string][]byte{"string array": strArray, "count overflow": intArray} {
		t.Run(name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "m.gguf")
			if err := os.WriteFile(p, append(b, make([]byte, 64)...), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := GetOrLoadEIF(p); err == nil {
				t.Fatal("corrupt metadata was accepted")
			}
		})
	}
}

// A partly downloaded model has a complete header. It must not load: its
// missing weights fault, or give wrong vectors, on first use.
func TestEIFLoad_RejectsPartlyDownloadedModel(t *testing.T) {
	src := filepath.Join(os.Getenv("HOME"), ".gleann", "models", "multilingual-e5-small-q8_0.gguf")
	if v := os.Getenv("EIF_TRUNCATION_MODEL"); v != "" {
		src = v
	}
	fi, err := os.Stat(src)
	if err != nil {
		t.Skip("no model to truncate; set EIF_TRUNCATION_MODEL")
	}
	in, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	p := filepath.Join(t.TempDir(), "part.gguf")
	out, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.CopyN(out, in, fi.Size()/2); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := GetOrLoadEIF(p); err == nil {
		t.Fatal("half of a model file was accepted")
	}
}
