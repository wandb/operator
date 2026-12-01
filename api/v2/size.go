package v2

// sizeOrder lists the t-shirt sizes from smallest to largest.
var sizeOrder = []Size{SizeDev, SizeMicro, SizeSmall, SizeMedium, SizeLarge, SizeXLarge, SizeXXLarge}

// Rank returns the position of the size in the small-to-large ordering, or -1
// for an unknown size. It lets callers compare sizes without knowing the names.
func (s Size) Rank() int {
	for i, candidate := range sizeOrder {
		if candidate == s {
			return i
		}
	}
	return -1
}
