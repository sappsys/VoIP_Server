package diago

import (
	"context"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
)

// VoIP_Server patch. sipgo's Do and DoDigestAuth can return neither a response nor an
// error: a transaction terminated from elsewhere, for example when the client closes,
// reports that it is done before its error is set. Callers then crashed on the missing
// response. These versions always return one of the two.

func answered(res *sip.Response, err error) (*sip.Response, error) {
	if res == nil && err == nil {
		err = sip.ErrTransactionTerminated
	}
	return res, err
}

// ClientDo sends a request and waits for the final response.
func ClientDo(ctx context.Context, c *sipgo.Client, req *sip.Request, opts ...sipgo.ClientRequestOption) (*sip.Response, error) {
	return answered(c.Do(ctx, req, opts...))
}

// ClientDoDigestAuth repeats a challenged request with credentials.
func ClientDoDigestAuth(ctx context.Context, c *sipgo.Client, req *sip.Request, res *sip.Response, auth sipgo.DigestAuth) (*sip.Response, error) {
	return answered(c.DoDigestAuth(ctx, req, res, auth))
}

// Do sends a request in the dialog and waits for the final response.
func (d *DialogServerSession) Do(ctx context.Context, req *sip.Request) (*sip.Response, error) {
	return answered(d.DialogServerSession.Do(ctx, req))
}

// Do sends a request in the dialog and waits for the final response.
func (d *DialogClientSession) Do(ctx context.Context, req *sip.Request) (*sip.Response, error) {
	return answered(d.DialogClientSession.Do(ctx, req))
}
