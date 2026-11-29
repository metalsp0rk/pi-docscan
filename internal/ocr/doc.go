// Package ocr invokes tesseract to add a text layer to a job's PDF and
// validates the output before it replaces the image PDF. It never links
// libtesseract (spec § Processing → PDF, § Decisions → Local OCR
// defaults to auto).
package ocr
