package app

import "github.com/lemon-casino/UNR/internal/networkmsg"

func (a *App) localizeNetworkError(err *error) {
	*err = networkmsg.Localize(*err, a.locale())
}
