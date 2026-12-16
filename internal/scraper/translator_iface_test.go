package scraper

import (
	"github.com/Agonie0v0/kurakeep/internal/scraper/merger"
	"github.com/Agonie0v0/kurakeep/internal/translator"
)

// The real translator plugs straight into Config.Translator.
var _ merger.Translator = (*translator.Translator)(nil)
