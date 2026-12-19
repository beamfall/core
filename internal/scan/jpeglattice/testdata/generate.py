# Regenerates the jpeglattice test fixtures (needs libjpeg-turbo cjpeg and
# ImageMagick): python3 generate.py <this directory>
import math, subprocess, sys, os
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
open('src.ppm', 'wb').write(b'P6\n%d %d\n255\n' % (W, H) + rgb)
open('src.pgm', 'wb').write(b'P5\n%d %d\n255\n' % (W, H) + gray)
def cj(name, args, src='src.ppm'):
    r = subprocess.run(['cjpeg', '-quality', '85', *args, src], stdin=subprocess.DEVNULL, capture_output=True, check=True)
    open(name, 'wb').write(r.stdout)
for tag, sf in [('444', '1x1'), ('422', '2x1'), ('420', '2x2'), ('440', '1x2'), ('411', '4x1')]:
    cj(f'{tag}-rst1.jpg', ['-sample', sf, '-restart', '1'])
    cj(f'{tag}-rst3b.jpg', ['-sample', sf, '-restart', '3B', '-optimize'])
cj('420-norst.jpg', ['-sample', '2x2'])
cj('420-progressive.jpg', ['-sample', '2x2', '-progressive'])
# image/jpeg rejects this progressive scan with restart intervals; the package must too.
cj('420-progressive-rst1.jpg', ['-sample', '2x2', '-progressive', '-restart', '1'])
cj('flex-rst1.jpg', ['-sample', '2x2,1x1,2x1', '-restart', '1'])
cj('gray-rst1.jpg', ['-restart', '1'], 'src.pgm')
cj('rgb-rst1.jpg', ['-rgb', '-restart', '1'])
subprocess.run(['magick', 'src.ppm', '-colorspace', 'CMYK', '-quality', '85', 'cmyk.jpg'], stdin=subprocess.DEVNULL, check=True)
os.remove('src.ppm'); os.remove('src.pgm')
