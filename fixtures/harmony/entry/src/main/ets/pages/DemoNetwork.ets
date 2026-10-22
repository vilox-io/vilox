import http from '@ohos.net.http'
import url from '@ohos.url'

export interface DemoConnection { apiOrigin: string; proxyURL: string }
export interface DemoHome { greeting: string }
export interface DemoProfile { label: string }
export interface DemoSearchItem { id: string; title: string }
export interface DemoSearch { items: DemoSearchItem[]; total: number }
interface DemoLogin { sessionToken: string }

export class DemoNetworkClient {
  private origin: string
  private host: string
  private port: number
  private active: http.HttpRequest | undefined = undefined
  private closed: boolean = false

  constructor(configuration: string) {
    const config: DemoConnection = JSON.parse(configuration) as DemoConnection
    if (typeof config.apiOrigin !== 'string' || typeof config.proxyURL !== 'string') { throw new Error('Explicit Demo backend and proxy required') }
    const api = new url.URL(config.apiOrigin)
    const proxy = new url.URL(config.proxyURL)
    if (api.protocol !== 'http:' || api.username !== '' || api.password !== '' || api.search !== '' || api.hash !== '' || api.pathname !== '/') { throw new Error('Fixture HTTP origin required') }
    if (proxy.protocol !== 'http:' || proxy.hostname === '' || proxy.username !== '' || proxy.password !== '' || proxy.search !== '' || proxy.hash !== '' || proxy.pathname !== '/') { throw new Error('Explicit HTTP proxy required') }
    this.origin = api.origin
    this.host = proxy.hostname.startsWith('[') && proxy.hostname.endsWith(']') ? proxy.hostname.substring(1, proxy.hostname.length - 1) : proxy.hostname
    this.port = proxy.port === '' ? 80 : Number(proxy.port)
    if (!Number.isInteger(this.port) || this.port < 1 || this.port > 65535) { throw new Error('Proxy port invalid') }
  }

  private async request(method: http.RequestMethod, path: string, token: string, body?: string): Promise<string> {
    if (!path.startsWith('/') || path.startsWith('//')) { throw new Error('Relative fixture path required') }
    if (this.closed) { throw new Error('Demo page closed') }
    const request = http.createHttp()
    this.active = request
    const headers: Record<string, string> = { 'Content-Type': 'application/json', 'Accept': 'application/json' }
    if (token !== '') { headers['Authorization'] = 'Bearer ' + token }
    try {
      const response = await request.request(this.origin + path, { method: method, header: headers, extraData: body,
        usingProxy: { host: this.host, port: this.port, exclusionList: [] }, usingCache: false,
        expectDataType: http.HttpDataType.STRING, maxLimit: 65536, connectTimeout: 10000, readTimeout: 10000 })
      if (response.responseCode < 200 || response.responseCode >= 300) { throw new Error('HTTP ' + response.responseCode.toString()) }
      return response.result.toString()
    } finally { request.destroy(); if (this.active === request) { this.active = undefined } }
  }

  async login(username: string, password: string): Promise<string> {
    const response: DemoLogin = JSON.parse(await this.request(http.RequestMethod.POST, '/login', '', JSON.stringify({ username: username, password: password }))) as DemoLogin
    if (typeof response.sessionToken !== 'string' || response.sessionToken.length < 24) { throw new Error('Invalid fixture login response') }
    return response.sessionToken
  }

  async home(token: string): Promise<DemoHome> {
    const response: DemoHome = JSON.parse(await this.request(http.RequestMethod.GET, '/home', token)) as DemoHome
    if (typeof response.greeting !== 'string') { throw new Error('Invalid fixture home response') }
    return response
  }

  async profile(token: string): Promise<DemoProfile> {
    const response: DemoProfile = JSON.parse(await this.request(http.RequestMethod.GET, '/profile', token)) as DemoProfile
    if (typeof response.label !== 'string') { throw new Error('Invalid fixture profile response') }
    return response
  }

  async search(token: string, query: string): Promise<DemoSearch> {
    const response: DemoSearch = JSON.parse(await this.request(http.RequestMethod.GET, '/search?q=' + encodeURIComponent(query), token)) as DemoSearch
    if (!Array.isArray(response.items) || !Number.isInteger(response.total) || response.total !== response.items.length) { throw new Error('Invalid fixture search response') }
    for (const item of response.items) { if (typeof item.title !== 'string' || typeof item.id !== 'string') { throw new Error('Invalid fixture search item') } }
    return response
  }

  close(): void { this.closed = true; if (this.active) { this.active.destroy(); this.active = undefined } }
}
