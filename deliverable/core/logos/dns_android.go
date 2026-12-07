//go:build android && cgo

package logos

/*
#cgo LDFLAGS: -landroid
#include <stdlib.h>
#include <stdint.h>
#include <poll.h>
#include <android/multinetwork.h>

static int most_txt_query(const char *name) {
	return android_res_nquery(0, name, 1, 16, 0); // the default network, class IN, type TXT
}

static int most_wait(int fd, int ms) {
	struct pollfd p = { .fd = fd, .events = POLLIN };
	return poll(&p, 1, ms);
}
*/
import "C"

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unsafe"

	"golang.org/x/net/dns/dnsmessage"
)

// SystemResolver is Android's own DNS resolver for the default network (android_res_nquery), which
// follows the phone's Private DNS setting (sender-logos.md "Lookups and caching"). Go's resolver
// cannot be used for TXT records on Android: it reads /etc/resolv.conf, which Android lacks.
func SystemResolver() Resolver { return androidResolver{} }

type androidResolver struct{}

var errNotFound = errors.New("no such record")

// IsNotFound reports a name that does not exist or has no record of the type.
func IsNotFound(err error) bool { return errors.Is(err, errNotFound) }

// NotFound is the error a fake resolver returns for a missing name.
func NotFound() error { return errNotFound }

func (androidResolver) LookupTXT(ctx context.Context, name string) ([]string, error) {
	cname := C.CString(name)
	defer C.free(unsafe.Pointer(cname))
	fd := C.most_txt_query(cname)
	if fd < 0 {
		return nil, fmt.Errorf("DNS query for %s failed (%d)", name, int(fd))
	}
	for {
		r := C.most_wait(fd, 200)
		if r > 0 {
			break
		}
		if r < 0 || ctx.Err() != nil {
			C.android_res_cancel(fd)
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, fmt.Errorf("DNS query for %s failed", name)
		}
	}
	buf := make([]byte, 8192)
	var rcode C.int
	n := C.android_res_nresult(fd, &rcode, (*C.uint8_t)(unsafe.Pointer(&buf[0])), C.size_t(len(buf)))
	if n < 0 {
		return nil, fmt.Errorf("DNS answer for %s failed (%d)", name, int(n))
	}
	if rcode == 3 { // NXDOMAIN
		return nil, errNotFound
	}
	if rcode != 0 {
		return nil, fmt.Errorf("DNS answer for %s: rcode %d", name, int(rcode))
	}
	out, err := parseTXT(buf[:int(n)])
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, errNotFound
	}
	return out, nil
}

// parseTXT returns a DNS answer's TXT records, each record's strings joined.
func parseTXT(msg []byte) ([]string, error) {
	var p dnsmessage.Parser
	if _, err := p.Start(msg); err != nil {
		return nil, err
	}
	if err := p.SkipAllQuestions(); err != nil {
		return nil, err
	}
	var out []string
	for {
		h, err := p.AnswerHeader()
		if errors.Is(err, dnsmessage.ErrSectionDone) {
			break
		} else if err != nil {
			return nil, err
		}
		if h.Type != dnsmessage.TypeTXT {
			if err = p.SkipAnswer(); err != nil {
				return nil, err
			}
			continue
		}
		r, err := p.TXTResource()
		if err != nil {
			return nil, err
		}
		out = append(out, strings.Join(r.TXT, ""))
	}
	return out, nil
}
