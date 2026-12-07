//go:build !no_signal

package localmx

// mautrix-signal's libsignalgo links -lsignal_ffi (the Rust libsignal-ffi). scripts/build-libsignal.sh
// builds the static archive at the version deps.lock pins into deliverable/build/third_party; these
// search paths let every build of the core find it without environment variables. On Android, the
// C++ runtime libsignal's BoringSSL needs is linked statically (build-libsignal.sh puts a libc++.a
// linker script beside the archive), so the APK needs no libc++_shared.so. Build with
// -tags no_signal to leave Signal out where no archive was built.

/*
#cgo android,arm64 LDFLAGS: -L${SRCDIR}/../../build/third_party/libsignal-ffi/aarch64-linux-android
#cgo darwin,arm64 LDFLAGS: -L${SRCDIR}/../../build/third_party/libsignal-ffi/aarch64-apple-darwin
#cgo darwin,amd64 LDFLAGS: -L${SRCDIR}/../../build/third_party/libsignal-ffi/x86_64-apple-darwin
#cgo linux,!android,amd64 LDFLAGS: -L${SRCDIR}/../../build/third_party/libsignal-ffi/x86_64-unknown-linux-gnu
#cgo linux,!android,arm64 LDFLAGS: -L${SRCDIR}/../../build/third_party/libsignal-ffi/aarch64-unknown-linux-gnu
*/
import "C"
