# Regenerates the jpeglattice test fixtures (needs libjpeg-turbo cjpeg and
# ImageMagick): python3 generate.py <this directory>, then refresh the manifest
# with shasum -a 256 *.jpg > SHA256SUMS.
import math, subprocess, sys, os, tempfile
os.chdir(sys.argv[1])
W, H = 157, 101  # odd sizes exercise partial MCUs
def px(x, y):
    r = int(127 + 120 * math.sin(x / 7.0) * math.cos(y / 11.0))
    g = int((x * 255) // (W - 1))
    b = int(255 if ((x // 9) + (y // 6)) % 2 else 30 + (y * 200) // (H - 1))
    return r, g, b
rgb = bytearray(); gray = bytearray()
for y in range(H):
    for x in range(W):
        r, g, b = px(x, y); rgb += bytes((r, g, b)); gray.append((r * 3 + g * 5 + b * 2) // 10)
# The source images are intermediates: keep them in a temporary directory so
# existing files in the output directory are never overwritten or removed.
tmp = tempfile.TemporaryDirectory()
ppm = os.path.join(tmp.name, 'src.ppm'); pgm = os.path.join(tmp.name, 'src.pgm')
open(ppm, 'wb').write(b'P6\n%d %d\n255\n' % (W, H) + rgb)
open(pgm, 'wb').write(b'P5\n%d %d\n255\n' % (W, H) + gray)
def cj(name, args, src=ppm):
    r = subprocess.run(['cjpeg', '-quality', '85', *args, src], stdin=subprocess.DEVNULL, capture_output=True, check=True)
    open(name, 'wb').write(r.stdout)
with tmp:
    for tag, sf in [('444', '1x1'), ('422', '2x1'), ('420', '2x2'), ('440', '1x2'), ('411', '4x1'), ('410', '4x2')]:
        cj(f'{tag}-rst1.jpg', ['-sample', sf, '-restart', '1'])
        cj(f'{tag}-rst3b.jpg', ['-sample', sf, '-restart', '3B', '-optimize'])
    cj('420-norst.jpg', ['-sample', '2x2'])
    cj('420-progressive.jpg', ['-sample', '2x2', '-progressive'])
    # Progressive scans with restart intervals that image/jpeg accepts.
    cj('444-progressive-rst1.jpg', ['-sample', '1x1', '-progressive', '-restart', '1'])
    cj('gray-progressive-rst1.jpg', ['-progressive', '-restart', '1'], pgm)
    # image/jpeg rejects this progressive scan with restart intervals; the package must too.
    cj('420-progressive-rst1.jpg', ['-sample', '2x2', '-progressive', '-restart', '1'])
    cj('flex-rst1.jpg', ['-sample', '2x2,1x1,2x1', '-restart', '1'])
    cj('gray-rst1.jpg', ['-restart', '1'], pgm)
    cj('rgb-rst1.jpg', ['-rgb', '-restart', '1'])
    subprocess.run(['magick', ppm, '-colorspace', 'CMYK', '-quality', '85', 'cmyk.jpg'], stdin=subprocess.DEVNULL, check=True)

# One photo-sized fixture: its short side reaches the scan package's
# sampleJPEGMinSide (1152), so ImagePHash takes the sampled decode, where the
# lattice skips most blocks, and its restart intervals split across workers.
LW, LH = 1157, 1153
def large_px(x, y):
    r = int(127 + 120 * math.sin(x / 37.0) * math.cos(y / 53.0))
    g = (x * 255) // (LW - 1)
    b = 255 if ((x // 47) + (y // 31)) % 2 else 30 + (y * 200) // (LH - 1)
    return r, g, b
large = bytearray()
for y in range(LH):
    for x in range(LW):
        large += bytes(large_px(x, y))
with tempfile.TemporaryDirectory() as ltmp:
    lppm = os.path.join(ltmp, 'large.ppm')
    open(lppm, 'wb').write(b'P6\n%d %d\n255\n' % (LW, LH) + large)
    r = subprocess.run(['cjpeg', '-quality', '75', '-sample', '2x2', '-restart', '7', '-optimize', lppm],
                       stdin=subprocess.DEVNULL, capture_output=True, check=True)
    open('420-large-rst7.jpg', 'wb').write(r.stdout)
