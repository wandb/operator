package v2

// sizeOrder lists the canonical t-shirt sizes from smallest to largest.
var sizeOrder = []Size{SizeDev, SizeMicro, SizeSmall, SizeMedium, SizeLarge, SizeXLarge, Size2XLarge}

// Rank returns the position of the size in the small-to-large ordering, or -1
// for an unknown size. It lets callers compare sizes without knowing the names.
// Legacy spellings rank the same as their canonical form.
func (s Size) Rank() int {
	canonical := s.Canonical()
	for i, candidate := range sizeOrder {
		if candidate == canonical {
			return i
		}
	}
	return -1
}
