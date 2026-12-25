package musicxml

import (
	"archive/zip"
	"bytes"
	"math/rand/v2"
	"os"
	"testing"
)

// Use the same score and linked fixtures as BenchmarkStrictLoading. Large
// adds an incompressible resource so an archive-sized copy is visible even
// when XML processing dominates the small archives.
func mxlArchiveFixture(t testing.TB, name string) []byte {
	t.Helper()
	switch name {
	case "Large":
		data := make([]byte, 4<<20)
		_, _ = rand.NewChaCha8([32]byte{}).Read(data)
		copy(data, "%PDF-1.4\n")
		copy(data[len(data)-6:], "%%EOF\n")
		return structuralRolesArchive(`<container><rootfiles><rootfile full-path="score.musicxml"/><rootfile full-path="other.pdf" media-type="application/pdf"/></rootfiles></container>`,
			assessmentZIPFixture{name: "score.musicxml", body: structuralRolesScore(""), method: zip.Deflate},
			assessmentZIPFixture{name: "other.pdf", body: string(data), method: zip.Deflate})
	case "multiRootLinked":
		return structuralRolesArchive(`<container><rootfiles><rootfile full-path="score.musicxml"/><rootfile full-path="other.pdf" media-type="application/pdf"/></rootfiles></container>`,
			assessmentZIPFixture{name: "score.musicxml", body: structuralRolesScore(`<part-link xlink:href="part.musicxml"/>`)},
			assessmentZIPFixture{name: "part.musicxml", body: structuralRolesScore("")},
			assessmentZIPFixture{name: "other.pdf", body: "%PDF-1.4\n%%EOF\n"})
	case "MozaChlo":
		name = "MozaChloSample"
	}
	data, err := os.ReadFile("testdata/official/" + name + ".musicxml")
	if err != nil {
		t.Fatal(err)
	}
	return ruleStepMXL(t, data)
}

func BenchmarkMXLArchive(b *testing.B) {
	for _, name := range []string{"MozartTrio", "MozaChlo", "multiRootLinked", "Large"} {
		b.Run(name+"/default", func(b *testing.B) {
			data := mxlArchiveFixture(b, name)
			b.Run("Package", func(b *testing.B) {
				benchmarkValidation(b, func() {
					p, err := DecodeMXLPackage(bytes.NewReader(data))
					if err != nil || p == nil || p.Document == nil {
						b.Fatalf("decode: %v", err)
					}
				})
			})
			if name == "Large" {
				b.Run("MXL", func(b *testing.B) {
					benchmarkValidation(b, func() { benchmarkStrictMXL(b, data, DecodeMXLAssessmentOptions{}, 2, 1) })
				})
			}
		})
	}
}
