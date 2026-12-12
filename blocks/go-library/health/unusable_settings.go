package health

import (
	"context"
	"time"
)

const usingTheSettings = "using the settings"

func (p *Problems) WaitUntilStoppedBecauseSettingsAreUnusable(ctx context.Context, failure error) {
	if ctx.Err() != nil {
		return
	}
	p.log.Error(
		"cannot use its settings, so it does nothing until it is stopped; it reads its settings only when it starts",
		"error", failure,
	)
	p.Report(usingTheSettings, failure, time.Now())
	<-ctx.Done()
}
