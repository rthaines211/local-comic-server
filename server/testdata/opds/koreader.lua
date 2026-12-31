-- Opens the catalog with KOReader's own code (opdsparser.lua and
-- opdsbrowser.lua, beside this file) and says what it lists, one feed to a line.
-- Only KOReader's screens and its network are left out: a page comes from the
-- folder the test wrote it to.
local dir, feeds = arg[1], arg[2]
package.path = dir .. "/?.lua;" .. package.path

local function nothing()
    return setmetatable({}, { __index = function() return function() end end, __call = function(_, s) return s end })
end
for name in ([[ui/bidi ui/widget/buttondialog cache ui/widget/checkbutton ui/widget/confirmbox cookiejar
    ui/widget/infomessage ui/widget/inputdialog ui/widget/multiinputdialog ui/network/manager
    ui/widget/notification opdsclient opdsdownloadlist opdspse ui/widget/spinwidget ui/widget/textboxwidget
    ui/widget/textviewer ui/trapper ui/uimanager ffi/util apps/filemanager/filemanagerutil
    libs/libkoreader-lfs logger ltn12 socketutil gettext]]):gmatch("%S+") do
    package.preload[name] = nothing
end
package.preload["document/documentregistry"] = function()
    return { hasProvider = function() return false end } -- so only what the catalog calls a download counts
end
package.preload["ui/widget/menu"] = function()
    return { extend = function(_, o) return o end }
end
package.preload["util"] = function()
    return {
        unicodeCodepointToUtf8 = function(c)
            if c < 0x80 then return string.char(c) end
            if c < 0x800 then return string.char(0xC0 + math.floor(c / 64), 0x80 + c % 64) end
            if c < 0x10000 then
                return string.char(0xE0 + math.floor(c / 4096), 0x80 + math.floor(c / 64) % 64, 0x80 + c % 64)
            end
            return string.char(0xF0 + math.floor(c / 262144), 0x80 + math.floor(c / 4096) % 64,
                0x80 + math.floor(c / 64) % 64, 0x80 + c % 64)
        end,
        stringEndsWith = function(s, e) return s:sub(-#e) == e end,
        getFileNameSuffix = function(s) return s:match("%.([^.]*)$") or "" end,
    }
end

local Parser = require("opdsparser")
local Browser = require("opdsbrowser")

local files, order = {}, {}
for line in io.lines(feeds .. "/index.tsv") do
    local file, url = line:match("^(.-)\t(.*)$")
    files[url] = file
    table.insert(order, url)
end
function Browser:parseFeed(url)
    local f = assert(io.open(feeds .. "/" .. assert(files[url], "KOReader asks for " .. url), "rb"))
    local text = f:read("*a")
    f:close()
    return Parser:parse(text)
end

local function quote(s)
    if s == nil then return '""' end
    return '"' .. tostring(s):gsub('[%c"\\]', function(c) return ("\\u%04x"):format(c:byte()) end) .. '"'
end

for _, url in ipairs(order) do
    if not files[url]:find("%.osd$") then
        local catalog = Browser:parseFeed(url)
        local items = Browser:genItemTableFromCatalog(catalog, url)
        local entries = {}
        for _, item in ipairs(items) do
            local download, stream, count, last
            for _, a in ipairs(item.acquisitions) do
                if a.count then
                    stream, count, last = a.href, a.count, a.last_read
                else
                    download = a.href
                end
            end
            -- A tap opens what can be read before what can be browsed.
            table.insert(entries, ('{"title":%s,"browse":%s,"download":%s,"stream":%s,"count":%d,"last":%d,"cover":%s,"thumb":%s}'):format(
                quote(item.title), quote(#item.acquisitions == 0 and item.url or nil), quote(download), quote(stream),
                count or 0, last or 0, quote(item.image), quote(item.thumbnail)))
        end
        print(('{"url":%s,"title":%s,"next":%s,"previous":%s,"search":%s,"entries":[%s]}'):format(
            quote(url), quote(catalog.feed.title), quote(items.hrefs.next), quote(items.hrefs.previous),
            quote(Browser.search_url and (Browser.search_url:gsub("%%s", "QUERY"))), table.concat(entries, ",")))
    end
end
