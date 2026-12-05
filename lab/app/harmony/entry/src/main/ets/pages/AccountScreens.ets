import { labGet, labPost, NetResult } from './LabNet';

interface AccountIdentity { token: string; username: string; }
interface AccountDetails { displayName: string; tier: string; badge?: string; }
interface SearchResults { query: string; items: string[]; }

export class LabAccount {
  static token: string = '';
  static username: string = '';
  static clear(): void { LabAccount.token = ''; LabAccount.username = ''; }
  static accept(text: string): void {
    const body = JSON.parse(text) as AccountIdentity;
    if (typeof body.token !== 'string' || body.token.length === 0 ||
      typeof body.username !== 'string' || body.username.length === 0) {
      throw new Error('LAB_ACCOUNT_RESPONSE_INVALID');
    }
    LabAccount.username = body.username; LabAccount.token = body.token;
  }
}

@Component
export struct AccountScreen {
  route: string = '';
  onPush: (route: string) => void = () => {};
  onLogout: () => void = () => {};
  @State displayName: string = '';
  @State tier: string = '';
  @State badge: string = '';
  @State query: string = '';
  @State items: string[] = [];
  @State searched: boolean = false;
  @State error: string = '';
  @State busy: boolean = false;
  @State authenticated: boolean = false;

  aboutToAppear(): void {
    this.authenticated = LabAccount.token.length > 0;
    if (this.route !== 'search') { this.load(); }
  }

  async load(): Promise<void> {
    this.displayName = ''; this.tier = ''; this.badge = ''; this.error = ''; this.busy = true;
    try {
      const response: NetResult = await labGet(this.route === 'account' ? '/api/account' : '/api/profile',
        undefined, LabAccount.token);
      if (response.code !== 200) { this.error = 'HTTP ' + response.code; return; }
      const body = JSON.parse(response.body) as AccountDetails;
      this.displayName = body.displayName; this.tier = body.tier;
      if (body.badge !== undefined) { this.badge = body.badge; }
    } catch (error) { this.error = 'Network error'; }
    finally { this.busy = false; }
  }

  async search(): Promise<void> {
    this.items = []; this.searched = false; this.error = ''; this.busy = true;
    try {
      const response: NetResult = await labGet('/api/search?q=' + encodeURIComponent(this.query),
        undefined, LabAccount.token);
      if (response.code !== 200) { this.error = 'HTTP ' + response.code; return; }
      const body = JSON.parse(response.body) as SearchResults;
      this.items = body.items; this.searched = true;
    } catch (error) { this.error = 'Network error'; }
    finally { this.busy = false; }
  }

  async logout(): Promise<void> {
    this.error = ''; this.busy = true;
    try {
      const response: NetResult = await labPost('/api/logout', '{}', LabAccount.token);
      if (response.code !== 200) { this.error = 'HTTP ' + response.code; return; }
      LabAccount.clear(); this.authenticated = false; this.onLogout();
    } catch (error) { this.error = 'Network error'; }
    finally { this.busy = false; }
  }

  build() {
    Column({ space: 8 }) {
      if (this.busy) { LoadingProgress().width(24).height(24).id('lab-account-loading') }
      if (!this.authenticated) {
        Text('Authentication required').id('lab-account-unauthenticated')
        Button('Log in').id('lab-account-login').onClick(() => { this.onPush('login'); })
      } else if (this.route === 'search') {
        TextInput({ placeholder: 'Search', text: this.query }).id('lab-search-query')
          .onChange((value: string) => { this.query = value; })
        Button('Search').id('lab-search-submit').enabled(!this.busy).onClick(() => { this.search(); })
        if (this.searched) {
          Text('Results: ' + this.items.length).id('lab-search-count')
          Scroll() {
            Column({ space: 8 }) {
              ForEach(this.items, (item: string, index: number) => {
                Text(item).id('lab-search-item-' + index)
              }, (item: string, index: number) => index.toString() + ':' + item)
            }.alignItems(HorizontalAlign.Start).width('100%')
          }.align(Alignment.TopStart).layoutWeight(1).id('lab-search-results')
        }
      } else {
        if (this.displayName.length > 0) {
          Text('Hello, ' + this.displayName).id('lab-account-name')
          Text('Tier: ' + this.tier).id('lab-account-tier')
        }
        if (this.badge.length > 0) { Text(this.badge).id('lab-profile-badge') }
        if (this.route === 'account') {
          Button('Profile').id('lab-account-profile').onClick(() => { this.onPush('profile'); })
          Button('Search').id('lab-account-search').onClick(() => { this.onPush('search'); })
          Button('Log out').id('lab-account-logout').enabled(!this.busy).onClick(() => { this.logout(); })
        }
      }
      if (this.error.length > 0) { Text(this.error).id('lab-account-error') }
    }.padding(16).width('100%').height('100%').alignItems(HorizontalAlign.Start)
  }
}
