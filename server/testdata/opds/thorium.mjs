// Opens the catalog with the code Thorium Reader uses (r2-opds-js).
import { createRequire } from 'node:module'
import { feeds, STREAM, ACQUISITION, IMAGE, absolute, say } from './common.mjs'

const require = createRequire(import.meta.url)
const { DOMParser } = require('@xmldom/xmldom')
const { XML } = require('r2-utils-js/dist/es8-es2017/src/_utils/xml-js-mapper')
const { OPDS } = require('r2-opds-js/dist/es8-es2017/src/opds/opds1/opds')
const { convertOpds1ToOpds2 } = require('r2-opds-js/dist/es8-es2017/src/opds/converter')
const { initGlobalConverters_GENERIC, initGlobalConverters_OPDS } = require('r2-opds-js/dist/es8-es2017/src/opds/init-globals')
initGlobalConverters_OPDS()
initGlobalConverters_GENERIC()

for (const { url, text } of feeds) {
    const doc = new DOMParser({ onError: (level, message) => { throw new Error(`${url}: ${message}`) } }).parseFromString(text, 'text/xml')
    const feed = convertOpds1ToOpds2(XML.deserialize(doc, OPDS))
    const by = (links, rel) => absolute(links?.find(l => l.HasRel(rel))?.Href, url)
    if (feed.Groups?.length || feed.Facets?.length) throw new Error(`${url} has groups or facets`)
    if (feed.Publications?.length && feed.Navigation?.length) throw new Error(`${url} has lists and comics`)
    say({
        url, title: feed.Metadata.Title, next: by(feed.Links, 'next'), previous: by(feed.Links, 'previous'),
        entries: [
            ...(feed.Navigation ?? []).map(l => ({ title: l.Title, browse: absolute(l.Href, url) })),
            ...(feed.Publications ?? []).map(p => ({
                title: p.Metadata.Title, browse: '',
                download: by(p.Links, ACQUISITION), stream: by(p.Links, STREAM),
                cover: by(p.Images, IMAGE), thumb: by(p.Images, `${IMAGE}/thumbnail`),
            })),
        ],
    })
}
