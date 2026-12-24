package db

import (
	"testing"
	"time"
)

// SetLockTimes acorta, durante el test, lo que una migración espera a una tabla
// ocupada y lo que para entre intentos.
func SetLockTimes(t *testing.T, timeout, pause time.Duration) {
	oldTimeout, oldPause := lockTimeout, lockPause
	lockTimeout, lockPause = timeout, pause
	t.Cleanup(func() { lockTimeout, lockPause = oldTimeout, oldPause })
}
