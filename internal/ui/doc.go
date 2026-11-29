// Package ui renders the panel screens from controller state: Ready,
// Working, Check, Sent, and Settings. It is the only package allowed to
// import gioui.org; every other package must build with CGO_ENABLED=0
// (spec § The panel, § Code shape).
package ui
