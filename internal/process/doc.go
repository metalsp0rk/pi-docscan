// Package process holds the in-process pipeline stages — deskew and
// sharpen over the standard image package — and the pure-Go PDF
// assembly. It never shells out to an image tool or a PDF tool
// (spec § Processing, § Decisions → Deskew and sharpen stay in-process).
package process
