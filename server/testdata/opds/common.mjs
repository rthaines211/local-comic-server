// What foliate.mjs and thorium.mjs share: the feeds the test wrote, and one line
// for each, saying what the reader lists.
import { readFileSync } from 'node:fs'

const folder = process.argv[2]
export const files = readFileSync(`${folder}/index.tsv`, 'utf8').trim().split('\n').map(line => {
    const [file, url] = line.split('\t')
    return { url, isSearch: file.endsWith('.osd'), text: readFileSync(`${folder}/${file}`, 'utf8') }
})
export const feeds = files.filter(f => !f.isSearch)

export const STREAM = 'http://vaemendis.net/opds-pse/stream'
export const ACQUISITION = 'http://opds-spec.org/acquisition'
export const IMAGE = 'http://opds-spec.org/image'
export const absolute = (url, base) => url
    ? new URL(url, base).href.replaceAll('%7B', '{').replaceAll('%7D', '}') : ''
export const say = feed => console.log(JSON.stringify(feed))
