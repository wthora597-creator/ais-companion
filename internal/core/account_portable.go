//go:build !mag

package core

import "context"

var ConnectOnlineHook func(context.Context, []byte, RuntimeConfig) (AccountState, AccountRuntime)

func CheckAccount([]byte) AccountState                     { return AccountUnsupported }
func PrepareAccount([]byte) (AccountState, AccountRuntime) { return AccountUnsupported, nil }
func OpenAccount([]byte) (AccountState, AccountRuntime)    { return AccountUnsupported, nil }
func ConnectOnlineAccount(ctx context.Context, input []byte, cfg RuntimeConfig) (AccountState, AccountRuntime) {
	if hook := ConnectOnlineHook; hook != nil {
		return hook(ctx, input, cfg)
	}
	return AccountUnsupported, nil
}
