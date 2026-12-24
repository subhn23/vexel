package auth

import (
	"errors"
	"fmt"
	"strings"
)

type qrVersionSpec struct {
	version      int
	size         int
	numBlocks    int
	dataPerBlock int
	eccPerBlock  int
	alignCenters []int
}

// ISO/IEC 18004 Version 1..9 specifications for Error Correction Level L (8-bit byte count).
var qrVersionsL = []qrVersionSpec{
	{1, 21, 1, 19, 7, nil},
	{2, 25, 1, 34, 10, []int{6, 18}},
	{3, 29, 1, 55, 15, []int{6, 22}},
	{4, 33, 1, 80, 20, []int{6, 26}},
	{5, 37, 1, 108, 26, []int{6, 30}},
	{6, 41, 2, 68, 18, []int{6, 34}},
	{7, 45, 2, 78, 20, []int{6, 22, 38}},
	{8, 49, 2, 97, 24, []int{6, 24, 42}},
	{9, 53, 2, 116, 30, []int{6, 26, 46}},
}

var (
	gfExp [512]byte
	gfLog [256]byte
)

func init() {
	x := 1
	for i := 0; i < 255; i++ {
		gfExp[i] = byte(x)
		gfLog[x] = byte(i)
		x <<= 1
		if x&0x100 != 0 {
			x ^= 0x11d
		}
	}
	for i := 255; i < 512; i++ {
		gfExp[i] = gfExp[i-255]
	}
}

func gfMul(a, b byte) byte {
	if a == 0 || b == 0 {
		return 0
	}
	return gfExp[int(gfLog[a])+int(gfLog[b])]
}

func rsGeneratorPoly(deg int) []byte {
	poly := []byte{1}
	for i := 0; i < deg; i++ {
		next := make([]byte, len(poly)+1)
		factor := gfExp[i]
		for j, c := range poly {
			next[j] ^= c
			next[j+1] ^= gfMul(c, factor)
		}
		poly = next
	}
	return poly
}

func rsRemainder(data []byte, eccLen int) []byte {
	gen := rsGeneratorPoly(eccLen)
	res := make([]byte, len(data)+eccLen)
	copy(res, data)
	for i := 0; i < len(data); i++ {
		coef := res[i]
		if coef == 0 {
			continue
		}
		for j := 0; j < len(gen); j++ {
			res[i+j] ^= gfMul(gen[j], coef)
		}
	}
	return res[len(data):]
}

// QRCodeSVG renders a string (such as an otpauth:// URI) as a self-contained SVG QR code.
func QRCodeSVG(text string) (string, error) {
	raw := []byte(text)
	var spec *qrVersionSpec
	for i := range qrVersionsL {
		capBytes := qrVersionsL[i].numBlocks*qrVersionsL[i].dataPerBlock - 2
		if len(raw) <= capBytes {
			spec = &qrVersionsL[i]
			break
		}
	}
	if spec == nil {
		return "", errors.New("QR payload exceeds supported version 9 limit")
	}

	codewords := encodeQRCodewords(raw, spec)
	n := spec.size

	bestMask := 0
	bestScore := int(^uint(0) >> 1)
	var bestGrid [][]bool

	for mask := 0; mask < 8; mask++ {
		grid, isFunc := buildQRMatrix(spec)
		placeDataBits(grid, isFunc, codewords, mask)
		applyFormatBits(grid, mask)
		if spec.version >= 7 {
			applyVersionBits(grid, spec.version)
		}
		score := scoreQR(grid, n)
		if score < bestScore {
			bestScore = score
			bestMask = mask
			bestGrid = grid
		}
	}
	_ = bestMask

	const quiet = 4
	dim := n + 2*quiet
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" width="220" height="220" shape-rendering="crispEdges" role="img" aria-label="TOTP QR Code">`, dim, dim)
	fmt.Fprintf(&b, `<rect width="%d" height="%d" fill="#ffffff"/>`, dim, dim)
	b.WriteString(`<path fill="#111111" d="`)
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			if bestGrid[y][x] {
				fmt.Fprintf(&b, "M%d,%dh1v1h-1z", x+quiet, y+quiet)
			}
		}
	}
	b.WriteString(`"/></svg>`)
	return b.String(), nil
}

func encodeQRCodewords(data []byte, spec *qrVersionSpec) []byte {
	totalData := spec.numBlocks * spec.dataPerBlock
	var bits []bool
	appendBits := func(val, count int) {
		for i := count - 1; i >= 0; i-- {
			bits = append(bits, ((val>>i)&1) == 1)
		}
	}

	// Byte mode (0100) + 8-bit character count.
	appendBits(0b0100, 4)
	appendBits(len(data), 8)
	for _, b := range data {
		appendBits(int(b), 8)
	}
	// Terminator up to 4 bits.
	maxBits := totalData * 8
	for i := 0; i < 4 && len(bits) < maxBits; i++ {
		bits = append(bits, false)
	}
	for len(bits)%8 != 0 {
		bits = append(bits, false)
	}

	dataBytes := make([]byte, 0, totalData)
	for i := 0; i < len(bits); i += 8 {
		var v byte
		for j := 0; j < 8; j++ {
			if bits[i+j] {
				v |= 1 << (7 - j)
			}
		}
		dataBytes = append(dataBytes, v)
	}
	pad := []byte{0xEC, 0x11}
	for i := 0; len(dataBytes) < totalData; i++ {
		dataBytes = append(dataBytes, pad[i%2])
	}

	// Split into blocks, compute ECC, and interleave.
	blocks := make([][]byte, spec.numBlocks)
	eccs := make([][]byte, spec.numBlocks)
	off := 0
	for b := 0; b < spec.numBlocks; b++ {
		blocks[b] = dataBytes[off : off+spec.dataPerBlock]
		eccs[b] = rsRemainder(blocks[b], spec.eccPerBlock)
		off += spec.dataPerBlock
	}

	out := make([]byte, 0, totalData+spec.numBlocks*spec.eccPerBlock)
	for i := 0; i < spec.dataPerBlock; i++ {
		for b := 0; b < spec.numBlocks; b++ {
			out = append(out, blocks[b][i])
		}
	}
	for i := 0; i < spec.eccPerBlock; i++ {
		for b := 0; b < spec.numBlocks; b++ {
			out = append(out, eccs[b][i])
		}
	}
	return out
}

func buildQRMatrix(spec *qrVersionSpec) (grid, isFunc [][]bool) {
	n := spec.size
	grid = make([][]bool, n)
	isFunc = make([][]bool, n)
	for i := 0; i < n; i++ {
		grid[i] = make([]bool, n)
		isFunc[i] = make([]bool, n)
	}

	setFunc := func(x, y int, dark bool) {
		if x >= 0 && x < n && y >= 0 && y < n {
			grid[y][x] = dark
			isFunc[y][x] = true
		}
	}

	drawFinder := func(cx, cy int) {
		for dy := -4; dy <= 4; dy++ {
			for dx := -4; dx <= 4; dx++ {
				dist := maxAbs(dx, dy)
				dark := dist == 3 || dist <= 1
				if dist == 4 {
					dark = false
				}
				setFunc(cx+dx, cy+dy, dark)
			}
		}
	}
	drawFinder(3, 3)
	drawFinder(n-4, 3)
	drawFinder(3, n-4)

	// Alignment patterns
	for _, cy := range spec.alignCenters {
		for _, cx := range spec.alignCenters {
			if (cx == 6 && cy == 6) || (cx == 6 && cy == n-7) || (cx == n-7 && cy == 6) {
				continue
			}
			for dy := -2; dy <= 2; dy++ {
				for dx := -2; dx <= 2; dx++ {
					dist := maxAbs(dx, dy)
					setFunc(cx+dx, cy+dy, dist == 2 || dist == 0)
				}
			}
		}
	}

	// Timing patterns
	for i := 8; i < n-8; i++ {
		dark := i%2 == 0
		if !isFunc[6][i] {
			setFunc(i, 6, dark)
		}
		if !isFunc[i][6] {
			setFunc(6, i, dark)
		}
	}

	// Reserve format info areas & dark module
	for i := 0; i < 9; i++ {
		if i != 6 {
			isFunc[8][i] = true
			isFunc[i][8] = true
		}
	}
	for i := n - 8; i < n; i++ {
		isFunc[8][i] = true
		isFunc[i][8] = true
	}
	setFunc(8, n-8, true)

	// Reserve version info areas for v >= 7
	if spec.version >= 7 {
		for i := 0; i < 6; i++ {
			for j := 0; j < 3; j++ {
				isFunc[i][n-11+j] = true
				isFunc[n-11+j][i] = true
			}
		}
	}

	return grid, isFunc
}

func placeDataBits(grid, isFunc [][]bool, codewords []byte, mask int) {
	n := len(grid)
	bitIdx := 0
	totalBits := len(codewords) * 8
	up := true

	for right := n - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5
		}
		for step := 0; step < n; step++ {
			y := step
			if up {
				y = n - 1 - step
			}
			for dx := 0; dx < 2; dx++ {
				x := right - dx
				if isFunc[y][x] {
					continue
				}
				bit := false
				if bitIdx < totalBits {
					bit = ((codewords[bitIdx>>3] >> (7 - (bitIdx & 7))) & 1) == 1
					bitIdx++
				}
				if maskCond(mask, x, y) {
					bit = !bit
				}
				grid[y][x] = bit
			}
		}
		up = !up
	}
}

func maskCond(mask, x, y int) bool {
	switch mask {
	case 0:
		return (x+y)%2 == 0
	case 1:
		return y%2 == 0
	case 2:
		return x%3 == 0
	case 3:
		return (x+y)%3 == 0
	case 4:
		return (y/2+x/3)%2 == 0
	case 5:
		return (x*y)%2+(x*y)%3 == 0
	case 6:
		return ((x*y)%2+(x*y)%3)%2 == 0
	case 7:
		return ((x+y)%2+(x*y)%3)%2 == 0
	default:
		return false
	}
}

func applyFormatBits(grid [][]bool, mask int) {
	n := len(grid)
	// ECC Level L = 01
	data := (0b01 << 3) | (mask & 0x7)
	rem := data
	for i := 0; i < 10; i++ {
		rem = (rem << 1) ^ ((rem >> 9) * 0x537)
	}
	bits := ((data << 10) | rem) ^ 0x5412

	for i := 0; i <= 5; i++ {
		grid[8][i] = ((bits >> i) & 1) == 1
	}
	grid[8][7] = ((bits >> 6) & 1) == 1
	grid[8][8] = ((bits >> 7) & 1) == 1
	grid[7][8] = ((bits >> 8) & 1) == 1
	for i := 9; i < 15; i++ {
		grid[14-i][8] = ((bits >> i) & 1) == 1
	}

	for i := 0; i < 8; i++ {
		grid[8][n-1-i] = ((bits >> i) & 1) == 1
	}
	for i := 8; i < 15; i++ {
		grid[n-15+i][8] = ((bits >> i) & 1) == 1
	}
}

func applyVersionBits(grid [][]bool, version int) {
	n := len(grid)
	rem := version
	for i := 0; i < 12; i++ {
		rem = (rem << 1) ^ ((rem >> 11) * 0x1F25)
	}
	bits := (version << 12) | rem
	for i := 0; i < 18; i++ {
		bit := ((bits >> i) & 1) == 1
		a := n - 11 + i%3
		b := i / 3
		grid[b][a] = bit
		grid[a][b] = bit
	}
}

func scoreQR(grid [][]bool, n int) int {
	penalty := 0
	// Rule 1: adjacent modules in row/column
	for y := 0; y < n; y++ {
		runColor := grid[y][0]
		runLen := 1
		for x := 1; x < n; x++ {
			if grid[y][x] == runColor {
				runLen++
			} else {
				if runLen >= 5 {
					penalty += 3 + (runLen - 5)
				}
				runColor = grid[y][x]
				runLen = 1
			}
		}
		if runLen >= 5 {
			penalty += 3 + (runLen - 5)
		}
	}
	for x := 0; x < n; x++ {
		runColor := grid[0][x]
		runLen := 1
		for y := 1; y < n; y++ {
			if grid[y][x] == runColor {
				runLen++
			} else {
				if runLen >= 5 {
					penalty += 3 + (runLen - 5)
				}
				runColor = grid[y][x]
				runLen = 1
			}
		}
		if runLen >= 5 {
			penalty += 3 + (runLen - 5)
		}
	}

	// Rule 2: 2x2 blocks
	for y := 0; y < n-1; y++ {
		for x := 0; x < n-1; x++ {
			c := grid[y][x]
			if grid[y][x+1] == c && grid[y+1][x] == c && grid[y+1][x+1] == c {
				penalty += 3
			}
		}
	}

	// Rule 3: finder-like patterns
	for y := 0; y < n; y++ {
		for x := 0; x <= n-11; x++ {
			if matchFinderLikeRow(grid, y, x) {
				penalty += 40
			}
		}
	}
	for x := 0; x < n; x++ {
		for y := 0; y <= n-11; y++ {
			if matchFinderLikeCol(grid, x, y) {
				penalty += 40
			}
		}
	}

	// Rule 4: dark ratio
	dark := 0
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			if grid[y][x] {
				dark++
			}
		}
	}
	total := n * n
	k := (dark*100)/total - 50
	if k < 0 {
		k = -k
	}
	penalty += (k / 5) * 10
	return penalty
}

func matchFinderLikeRow(g [][]bool, y, x int) bool {
	p1 := [11]bool{true, false, true, true, true, false, true, false, false, false, false}
	p2 := [11]bool{false, false, false, false, true, false, true, true, true, false, true}
	m1, m2 := true, true
	for i := 0; i < 11; i++ {
		if g[y][x+i] != p1[i] {
			m1 = false
		}
		if g[y][x+i] != p2[i] {
			m2 = false
		}
	}
	return m1 || m2
}

func matchFinderLikeCol(g [][]bool, x, y int) bool {
	p1 := [11]bool{true, false, true, true, true, false, true, false, false, false, false}
	p2 := [11]bool{false, false, false, false, true, false, true, true, true, false, true}
	m1, m2 := true, true
	for i := 0; i < 11; i++ {
		if g[y+i][x] != p1[i] {
			m1 = false
		}
		if g[y+i][x] != p2[i] {
			m2 = false
		}
	}
	return m1 || m2
}

func maxAbs(a, b int) int {
	if a < 0 {
		a = -a
	}
	if b < 0 {
		b = -b
	}
	if a > b {
		return a
	}
	return b
}
