//go:build !linux

package runtimehost

import "context"

func (o *OVSLifecycleObserver) observeNative(context.Context) OVSLifecycleEvidence {
	<-o.active
	return unknownOVSLifecycle("native-source-unsupported")
}
