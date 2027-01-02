// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package templates

import "context"

type noticeKey struct{}

// WithNotice returns ctx carrying a notice for the page being rendered: a
// short message the app layout shows as a toast, for example why a form the
// user asked for was not shown (controller.WithNotice puts it there).
// success says that something worked, rather than why something did not.
func WithNotice(ctx context.Context, message string, success bool) context.Context {
	return context.WithValue(ctx, noticeKey{}, notice{message, success})
}

type notice struct {
	message string
	success bool
}

// NoticeFrom returns the notice WithNotice stored in ctx, or "".
func NoticeFrom(ctx context.Context) string {
	n, _ := ctx.Value(noticeKey{}).(notice)
	return n.message
}

// NoticeVariant returns the toast variant for the notice in ctx.
func NoticeVariant(ctx context.Context) string {
	if n, _ := ctx.Value(noticeKey{}).(notice); n.success {
		return "success"
	}
	return "warning"
}
