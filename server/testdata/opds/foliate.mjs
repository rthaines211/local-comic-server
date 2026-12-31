// Opens the catalog with Foliate's own code (opds.js, from foliate-js).
import { JSDOM } from 'jsdom'
import { getFeed, getOpenSearch, isOPDSCatalog } from './opds.js'
import { files, feeds, STREAM, ACQUISITION, IMAGE, absolute, say } from './common.mjs'

const parse = (text, type) => {
    const { DOMParser } = new JSDOM('').window
    const doc = new DOMParser().parseFromString(text, type)
    if (doc.querySelector('parsererror')) throw new Error(doc.documentElement.textContent)
    return doc
}

for (const { url, text } of feeds) {
    const feed = getFeed(parse(text, 'application/xml'))
    const by = (links, rel) => absolute(links.find(l => l.rel?.includes(rel))?.href, url)
    let search = ''
    const link = feed.links.find(l => l.rel?.includes('search') && l.type?.startsWith('application/opensearchdescription+xml'))
    if (link) {
        const at = absolute(link.href, url)
        const found = getOpenSearch(parse(files.find(f => f.url === at).text, 'application/xml'))
        search = absolute(found.search(new Map([[null, new Map([['searchTerms', 'QUERY']])]])), at)
    }
    if (feed.groups.length || feed.facets.length) throw new Error(`${url} has groups or facets`)
    const entries = feed.publications
        ? feed.publications.map(({ metadata, links, images }) => {
            if (!metadata) throw new Error(`${url} has a list among its comics`)
            const stream = links.find(l => l.rel?.includes(STREAM))
            return {
                title: metadata.title, browse: '',
                download: by(links, ACQUISITION), stream: absolute(stream?.href, url),
                cover: by(images, IMAGE), thumb: by(images, `${IMAGE}/thumbnail`),
            }
        })
        : (feed.navigation ?? []).map(item => {
            if (item.metadata) throw new Error(`${url} has a comic among its lists`)
            if (!isOPDSCatalog(item.type)) throw new Error(`${url}: ${item.title} isn't a catalog`)
            return { title: item.title, browse: absolute(item.href, url) }
        })
    say({ url, title: feed.metadata.title, next: by(feed.links, 'next'), previous: by(feed.links, 'previous'), search, entries })
}
