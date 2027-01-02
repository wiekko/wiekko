// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package model

// TransferredItem remembers that a requirement, task or defect left a product
// for another one (FR-180): the number it had there, which the product never
// assigns again, and the identifier that still leads to it.
type TransferredItem struct {
	ProductID      string // the product it left
	ItemID         string
	Kind           string // "requirement", "task" or "defect"
	Prefix         string // the identifier's prefix when the item left
	SequenceNumber int
	CreatedAt      string // RFC 3339
}

// Identifier is the identifier the item had in the product it left.
func (t *TransferredItem) Identifier() string {
	return EntityIdentifier(t.Prefix, t.SequenceNumber)
}
