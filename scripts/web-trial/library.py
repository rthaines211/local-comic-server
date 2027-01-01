"""Makes the trial's library in the folder given: made-up pages of a usual size."""
import io, os, sys, zipfile
from PIL import Image, ImageDraw
D = sys.argv[1]; T = os.path.join(os.path.dirname(__file__), '../../archive/testdata')
for s in ('Saga', 'Odd'): os.makedirs(f'{D}/comics/{s}', exist_ok=True)
for n in range(1, 4):
    with zipfile.ZipFile(f'{D}/comics/Saga/Saga {n:03d}.cbz', 'w') as z:
        for p in range(24):
            w, h = (3975, 3056) if p == 10 else (1988, 3056)
            im = Image.effect_noise((w // 4, h // 4), 60).resize((w, h)).convert('RGB'); d = ImageDraw.Draw(im)
            d.rectangle((100, 100, w - 100, h - 100), outline=(200, 40, 40), width=20); d.text((w // 3, h // 3), str(p + 1), fill=(255, 220, 0), font_size=900)
            b = io.BytesIO(); im.save(b, 'JPEG', quality=88); z.writestr(f'{p + 1:02d}.jpg', b.getvalue())
for e in ('jxl', 'heic', 'avif'):
    with zipfile.ZipFile(f'{D}/comics/Odd/Odd {e}.cbz', 'w') as z:
        for k in (1, 2): z.write(f'{T}/page.{e}', f'{k}.{e}')
with open(f'{D}/config.yaml', 'w') as f: f.write(f'port: {os.environ.get("PORT", "18081")}\ncomic_dirs: ["{D}/comics"]\ndb_path: "{D}/gutter.db"\n')
