package parser

import (
	"archive/zip"
	"bytes"
	"fmt"
	"strings"
)

const (
	DoctorDigitalText  = "Ardea Doctor Digital Sample"
	DoctorTXTText      = "Ardea Doctor TXT Sample"
	DoctorMarkdownText = "Ardea Doctor Markdown Sample"
	DoctorDOCXText     = "Ardea Doctor DOCX Sample"
	DoctorEPUBText     = "Ardea Doctor EPUB Sample"
)

func DoctorPDF(scan bool) []byte {
	resource := "/Font << /F1 5 0 R >>"
	object := "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>"
	content := "BT /F1 24 Tf 72 400 Td (" + DoctorDigitalText + ") Tj ET"
	if scan {
		// Rasterize SCAN TEST into a monochrome image, with no PDF text layer.
		glyphs := map[rune][7]byte{
			'S': {15, 16, 16, 14, 1, 1, 30}, 'C': {14, 17, 16, 16, 16, 17, 14},
			'A': {14, 17, 17, 31, 17, 17, 17}, 'N': {17, 25, 25, 21, 19, 19, 17},
			'T': {31, 4, 4, 4, 4, 4, 4}, 'E': {31, 16, 16, 30, 16, 16, 31},
		}
		var pixels strings.Builder
		for y := 0; y < 7; y++ {
			for _, r := range "SCAN TEST" {
				pixels.WriteByte(^(glyphs[r][y] << 2))
			}
		}
		resource = "/XObject << /Scan 5 0 R >>"
		object = fmt.Sprintf("<< /Type /XObject /Subtype /Image /Width 72 /Height 7 /ColorSpace /DeviceGray /BitsPerComponent 1 /Length %d >>\nstream\n%s\nendstream", pixels.Len(), pixels.String())
		content = "q 432 0 0 42 72 400 cm /Scan Do Q"
	}
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << " + resource + " >> /Contents 4 0 R >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content), content), object,
	}
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	offsets := []int{}
	for i, obj := range objects {
		offsets = append(offsets, buf.Len())
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", i+1, obj)
	}
	xref := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, n := range offsets {
		fmt.Fprintf(&buf, "%010d 00000 n \n", n)
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, xref)
	return buf.Bytes()
}

func DoctorTXT() []byte {
	return []byte(DoctorTXTText + "\n\nSecond paragraph of plain UTF-8 text for parser verification.\n")
}

func DoctorMarkdown() []byte {
	return []byte("# Ardea Doctor Markdown\n\n" + DoctorMarkdownText + ".\n\nSecond paragraph of Markdown body text.\n")
}

type doctorZipEntry struct {
	name    string
	content string
	store   bool
}

func doctorZip(entries []doctorZipEntry) []byte {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, entry := range entries {
		header := &zip.FileHeader{Name: entry.name, Method: zip.Deflate}
		if entry.store {
			header.Method = zip.Store
		}
		w, err := zw.CreateHeader(header)
		if err != nil {
			return nil
		}
		if _, err := w.Write([]byte(entry.content)); err != nil {
			return nil
		}
	}
	if err := zw.Close(); err != nil {
		return nil
	}
	return buf.Bytes()
}

func DoctorDOCX() []byte {
	return doctorZip([]doctorZipEntry{
		{name: "[Content_Types].xml", content: `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">
<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>
<Default Extension="xml" ContentType="application/xml"/>
<Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>
</Types>`},
		{name: "_rels/.rels", content: `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/>
</Relationships>`},
		{name: "word/document.xml", content: `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
<w:body>
<w:p><w:r><w:t>` + DoctorDOCXText + `</w:t></w:r></w:p>
<w:p><w:r><w:t>Second paragraph of DOCX body text.</w:t></w:r></w:p>
<w:sectPr/>
</w:body>
</w:document>`},
	})
}

func DoctorEPUB() []byte {
	return doctorZip([]doctorZipEntry{
		{name: "mimetype", content: "application/epub+zip", store: true},
		{name: "META-INF/container.xml", content: `<?xml version="1.0" encoding="UTF-8"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
<rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles>
</container>`},
		{name: "OEBPS/content.opf", content: `<?xml version="1.0" encoding="UTF-8"?>
<package xmlns="http://www.idpf.org/2007/opf" version="3.0" unique-identifier="bookid">
<metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
<dc:identifier id="bookid">urn:ardea:doctor:epub</dc:identifier>
<dc:title>Ardea Doctor EPUB</dc:title>
<dc:language>en</dc:language>
</metadata>
<manifest>
<item id="ch1" href="ch1.xhtml" media-type="application/xhtml+xml"/>
</manifest>
<spine><itemref idref="ch1"/></spine>
</package>`},
		{name: "OEBPS/ch1.xhtml", content: `<?xml version="1.0" encoding="UTF-8"?>
<html xmlns="http://www.w3.org/1999/xhtml"><head><title>Ardea Doctor EPUB</title></head><body><h1>Ardea Doctor EPUB</h1><p>` + DoctorEPUBText + `.</p></body></html>`},
	})
}
