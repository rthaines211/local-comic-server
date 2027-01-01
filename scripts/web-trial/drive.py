"""Reads a comic on LCS's trial web page with a real browser: drive.py <device>.
Devices: ipad, iphone (Safari in Apple's simulator), mac (Safari), windows (Edge),
android (Chrome in Android's emulator when ANDROID=1, else Chrome acting as a Pixel)."""
import base64, io, json, os, sys, time, urllib.request
from selenium import webdriver
from selenium.webdriver.common.action_chains import ActionChains
from selenium.webdriver.common.actions.action_builder import ActionBuilder
from selenium.webdriver.common.actions.pointer_input import PointerInput
from selenium.webdriver.common.keys import Keys

device = sys.argv[1]
base = os.environ.get('LCS', 'http://localhost:18081')

def driver():
    if device in ('ipad', 'iphone'):
        from selenium.webdriver.safari.options import Options
        o = Options()
        o.set_capability('platformName', 'iOS')
        o.set_capability('safari:useSimulator', True)
        o.set_capability('safari:deviceType', {'ipad': 'iPad', 'iphone': 'iPhone'}[device])
        # Right after the simulator starts, the Mac is too busy for Selenium's own patience.
        import subprocess
        subprocess.Popen(['safaridriver', '-p', '4445'])
        for n in range(20):
            try: return webdriver.Remote('http://127.0.0.1:4445', options=o)
            except Exception as e: print('not yet:', str(e)[:200], flush=True); time.sleep(15)
        raise SystemExit(f'RESULT {device} FAIL no Safari')
    if device == 'mac':
        return webdriver.Safari()
    if device == 'windows':
        return webdriver.Edge()
    o = webdriver.ChromeOptions()
    if os.environ.get('ANDROID'):
        o.add_experimental_option('androidPackage', 'com.android.chrome')
    else:
        o.add_argument('--headless=new')
        o.add_experimental_option('mobileEmulation', {'deviceName': 'Pixel 7'})
    return webdriver.Chrome(options=o)

def until(d, js, what, limit=30):
    end = time.time() + limit
    while time.time() < end:
        got = d.execute_script('return ' + js)
        if got: return got
        time.sleep(.05)
    raise SystemExit(f'RESULT {device} FAIL waiting for {what}')

def tap(d, x, y=.5):
    w, h = d.execute_script('return [innerWidth, innerHeight]')
    touch = device in ('ipad', 'iphone', 'android')
    a = ActionBuilder(d, mouse=PointerInput('touch' if touch else 'mouse', 'finger'))
    a.pointer_action.move_to_location(int(w * x), int(h * y)).pointer_down().pause(.05).pointer_up().pause(.05)
    a.perform()
    if device in ('ipad', 'iphone'): a.clear_actions() # its finger stays down without this

def say(*a): print('RESULT', device, *a, flush=True)

d = driver()
say('browser', d.capabilities.get('browserName'), d.capabilities.get('browserVersion'), d.capabilities.get('platformName'), d.capabilities.get('safari:platformVersion', ''))
d.get(base + '/read')
until(d, "document.querySelectorAll('#shelf a').length", 'the series')
say('screen', d.execute_script('return [innerWidth, innerHeight, devicePixelRatio, isSecureContext, !!document.documentElement.requestFullscreen, "wakeLock" in navigator].join()'))
d.execute_script("location.hash = '#/s/saga'")
until(d, "document.querySelectorAll('#shelf a[href^=\"#/c/\"]').length == 3", 'the comics')
d.execute_script("document.querySelector('#shelf a').click()")
count = "document.getElementById('count').textContent"
page = "document.getElementById('page')"
until(d, page + ".naturalWidth > 0 && " + page + ".alt", 'the first page')
at = d.execute_script('return ' + count)
say('opens at', at)
if device in ('ipad', 'iphone'):
    # The first tap can go to Safari's own tip on a new simulator: say what the page gets.
    import subprocess
    def shot():
        subprocess.run(['xcrun', 'simctl', 'io', 'booted', 'screenshot', 't.png'], capture_output=True)
        from PIL import Image
        i = Image.open('t.png').convert('RGB'); i.thumbnail((500, 500)); b = io.BytesIO(); i.save(b, 'JPEG', quality=50)
        print('SHOT', base64.b64encode(b.getvalue()).decode(), flush=True)
    d.execute_script("window.seen = []; for (const t of ['pointerdown','pointerup','pointercancel','touchstart','touchend','click']) addEventListener(t, e => seen.push(t + ' ' + Math.round(e.clientX||0) + ',' + Math.round(e.clientY||0)), true)")
    shot()
    for n in range(4):
        try: tap(d, .9)
        except Exception as e: print('tap:', str(e)[:200])
        time.sleep(3)
        say('tap', n + 1, d.execute_script('return ' + count), d.execute_script('return seen.splice(0).join(" | ")'))
    shot()
    while d.execute_script('return ' + count)[:2] != '1 ':
        was = d.execute_script('return ' + count); tap(d, .1); time.sleep(1)
        if was == d.execute_script('return ' + count): break
for n in range(8):
    was = d.execute_script('return ' + count)
    tap(d, .9)
    until(d, f"{count} != {json.dumps(was)}", 'a turn')
    until(d, f"{page}.alt == 'Page ' + {count}.split(' ')[0]", 'its picture')
    time.sleep(.6)
say('after 8 taps', d.execute_script('return ' + count), 'turns in ms', d.execute_script('return turns.join()'))
tap(d, .1); time.sleep(.6)
say('one back', d.execute_script('return ' + count))
if device in ('mac', 'windows'):
    ActionChains(d).send_keys(Keys.ARROW_RIGHT).perform(); time.sleep(.6)
    say('arrow key', d.execute_script('return ' + count))
time.sleep(1.2)
end = d.execute_script('return ' + count)
d.refresh()
until(d, page + ".naturalWidth > 0", 'the page after opening again')
say('place kept', end == d.execute_script('return ' + count))
shot = d.get_screenshot_as_png()
for kind in ('avif', 'heic', 'jxl'):
    d.execute_script("location.hash = '#/s/odd'")
    until(d, "document.querySelectorAll('#shelf a[href^=\"#/c/\"]').length == 3 && !document.getElementById('library').hidden && document.getElementById('title').textContent == 'Odd'", 'Odd')
    d.execute_script("[...document.querySelectorAll('#shelf a')].find(a => atob(a.hash.split('/')[2].replace(/-/g,'+').replace(/_/g,'/')).includes(arguments[0])).click()", kind)
    until(d, "!document.getElementById('reader').hidden", 'the reader'); time.sleep(1.5)
    say(kind, 'shown' if d.execute_script(f"return {page}.naturalWidth > 0 && !document.getElementById('note').textContent") else 'not shown')
# A hundred turns as fast as pages come: does the browser keep up, or reload the page?
d.execute_script("window.stays = 1; location.hash = '#/s/saga'")
until(d, "document.getElementById('title').textContent == 'Saga' && !document.getElementById('library').hidden", 'Saga')
d.execute_script("document.querySelectorAll('#shelf a')[1].click()")
until(d, page + ".naturalWidth > 0", 'another comic'); time.sleep(1)
d.set_script_timeout(100)
t = d.execute_async_script("""const done = arguments[0]; (async () => { turns.length = 0;
  for (let i = 0; i < 100; i++) await show(i % comic.pages);
  const s = turns.slice().sort((a, b) => a - b); done([s[s.length >> 1], s[Math.floor(s.length * .95)], s[s.length - 1], s.length].join()); })()""")
say('100 turns: median, 95th, slowest ms, count', t, 'same page', d.execute_script('return window.stays == 1'))
from PIL import Image
im = Image.open(io.BytesIO(shot)).convert('RGB'); im.thumbnail((420, 420)); b = io.BytesIO(); im.save(b, 'JPEG', quality=60)
print('PICTURE', device, base64.b64encode(b.getvalue()).decode())
d.quit()
