// FontsMerge merges glyphs chosen by character-set presets from several fonts
// into one TrueType font. Its window is drawn by MyGo's native UI.
package main

import (
	"log"

	"github.com/egoist/mygo"

	"github.com/byte-me-labs/fontsmerge/internal/app"
)

func main() {
	mygo.App.SetName("FontsMerge")
	a := app.New()
	mygo.App.WhenReady(a.Start)
	if err := mygo.App.Run(); err != nil {
		log.Printf("运行失败: %v", err)
	}
}
