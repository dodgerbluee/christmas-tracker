import { Component, OnInit } from '@angular/core';
import { CommonModule } from '@angular/common';
import { FormsModule } from '@angular/forms';
import { bootstrapApplication } from '@angular/platform-browser';
import { GiftOrnament } from './ornament';
import { TrackerModal } from './modal';
import { AccountAction, AccountMenu } from './account-menu';

type HomeTab = 'lists' | 'compare' | 'checklist';
interface ChecklistTask { id: number; name: string; yearly: boolean; done: boolean }

type Theme = 'system' | 'light' | 'dark';

type Role = 'owner' | 'viewer' | 'editor';
const milestones = ['Purchased', 'Received', 'Wrapped'] as const;
type GiftStatus = 'Idea' | (typeof milestones)[number] | 'Wish List' | 'Unspecified';
interface Account { id: number; username: string; admin: boolean; hasPassword: boolean }
interface AdminUser extends Account { hasOidc: boolean }
interface Session { user: Account | null; password: boolean; oidc: boolean; providerName: string; setup: boolean }
interface TaxSettings { ratePpm: number | null }
interface AccountPreferences { theme: Theme | null; hasAvatar: boolean }
interface LoginSettings {
  revision: number; password: boolean; enabled: boolean; autoRegister: boolean;
  name: string; issuer: string; clientId: string; hasSecret: boolean; callbackUrl: string;
}
interface Group { id: number; name: string }
interface GiftList { id: number; groupId: number; group: string; owner: string; year: number; role: Role }
interface GiftDetails {
  recipient: string; name: string; priceCents: number | null; status: GiftStatus;
  giver: string; category: string; notes: string; giftNumber: string;
}
interface Gift extends GiftDetails {
  id: number; recipientId: number; splitCount: number; manualGiftNumber?: string;
  numbered?: boolean; bundleId?: number;
}
interface GiftRow {
  gift: Gift; items: Gift[]; name: string; status: GiftStatus | 'Mixed'; giver: string;
  price: number | null; partial: boolean; hasStocking: boolean;
}
interface GiftEvent {
  id: number; actor: string; action: string; recipient: string; items: string; created: number;
}
interface PendingMerge { gift: Gift; target: Gift; items: Gift[] }
type DropMode = 'before' | 'after' | 'combine';
interface Placement { recipient: string; groupId: number }
interface GiftRecipient extends Placement { groupChosen: boolean; newRecipient?: boolean }
type Distribution = 'split' | 'duplicate';
interface Share { username: string; role: 'viewer' | 'editor' }
type GiftDraft = Omit<GiftDetails, 'priceCents' | 'recipient'> & {
  id?: number; price: number | null; recipients: GiftRecipient[]; distribution: Distribution;
};
interface CompareYear { year: number; gifts: Gift[]; rows: GiftRow[] }
interface Comparison { id: number; recipient: string; years: CompareYear[] }

class GiftChanges {
  status: GiftStatus | '' = '';
  giver = '';
  customGiver = '';
  category = '';
  customCategory = '';
  replaceNotes = false;
  notes = '';

  get valid() {
    if (this.giver === 'other' && !this.customGiver.trim()) return false;
    if (this.category === 'other' && !this.customCategory.trim()) return false;
    return !!(this.status || this.giver || this.category || this.replaceNotes);
  }

  private value(choice: string, custom: string) {
    if (choice === 'other') return custom.trim();
    if (choice === 'clear') return '';
    return choice || undefined;
  }

  get patch() {
    return {
      status: this.status || undefined,
      giver: this.value(this.giver, this.customGiver),
      category: this.value(this.category, this.customCategory),
      notes: this.replaceNotes ? this.notes : undefined
    };
  }
}

class RequestError extends Error {
  constructor(message: string, readonly status: number) { super(message); }
}

async function api<T>(path: string, method = 'GET', data?: unknown): Promise<T> {
  const response = await fetch('/api' + path, {
    method,
    ...(data === undefined ? {} : { headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(data) })
  });
  if (!response.ok) {
    const body = await response.json().catch(() => ({}));
    throw new RequestError(body.error || 'The request could not be completed.', response.status);
  }
  return response.status === 204 ? undefined as T : response.json();
}

@Component({
  selector: 'gift-tracker',
  standalone: true,
  imports: [CommonModule, FormsModule, TrackerModal, AccountMenu, GiftOrnament],
  templateUrl: './app.html'
})
class App implements OnInit {
  theme: Theme = this.readTheme();
  private readonly systemTheme = window.matchMedia('(prefers-color-scheme: dark)');
  readonly currentYear = new Date().getFullYear();
  readonly givers = ['GG', 'Home', 'Santa'];
  customGiver = false;
  readonly statuses: GiftStatus[] = ['Idea', 'Wish List', ...milestones, 'Unspecified'];
  session?: Session;
  screen: 'home' | 'settings' | 'admin' = 'home';
  settingsTab: 'general' | 'account' | 'tax' = 'general';
  adminTab: 'users' | 'sso' = 'users';
  accountModal: 'username' | 'password' | 'avatar' | 'user' | 'sso' | 'delete-user' | null = null;
  accountPreferences?: AccountPreferences;
  taxSettings?: TaxSettings;
  taxRate: number | null = null;
  addedTax?: { before: number; cents: number; ratePpm: number };
  avatarUrl = '';
  profileUsername = '';
  currentPassword = '';
  nextPassword = '';
  confirmPassword = '';
  avatarFile?: File;
  selectedTheme: Theme = 'system';
  adminUsers: AdminUser[] = [];
  userToDelete?: AdminUser;
  readonly themeOptions: Theme[] = ['light', 'dark', 'system'];
  linkPassword = '';
  loginSettings?: LoginSettings;
  clientSecret = '';
  linking = false;
  error = '';
  notice = '';
  busy = false;
  tab: HomeTab = 'lists';
  checklistYear = this.currentYear;
  tasks: ChecklistTask[] = [];
  taskName = '';
  taskYearly = true;
  removingTask?: ChecklistTask;
  totalsVisible = false;
  year = this.currentYear;
  lists: GiftList[] = [];
  groups: Group[] = [];
  recipients: Group[] = [];
  list?: GiftList;
  private listGifts: Gift[] = [];
  progress = this.giftProgress([]);
  giftSections: { id: number; name: string; gifts: Gift[]; rows: GiftRow[]; ornament: number }[] = [];
  recipientGroups: Placement[] = [];
  shares: Share[] = [];
  sharing = false;
  shareDraft: Share = { username: '', role: 'viewer' };
  creating = false;
  newGroup = '';
  newGroupId = 0;
  groupMenuOpen = false;
  listOptionsOpen = false;
  private listOptionsTrigger?: HTMLElement;
  private pendingRecipientJump?: number;
  private toolbarReturnTarget?: HTMLElement;
  openedBundle?: GiftRow;
  pendingMerge?: PendingMerge;
  historyEvents?: GiftEvent[];
  draft?: GiftDraft;
  deleting?: Gift;
  draggedRecipient?: number;
  recipientTarget?: number;
  draggedGift?: Gift;
  private touchPointer?: number;
  private recipientPointer?: number;
  dropTarget?: { id: number; mode: DropMode };
  selecting = false;
  selectedGifts = new Set<number>();
  changes = new GiftChanges();
  editingBundle = false;
  orderMessage = '';
  leftYear = this.currentYear - 1;
  rightYear = this.currentYear;
  compareOwner = '';
  compareRecipient = 0;
  comparison: Comparison[] = [];

  private readTheme(): Theme {
    try {
      const saved = localStorage.getItem('christmas-theme');
      if (saved === 'light' || saved === 'dark') return saved;
    } catch {}
    return 'system';
  }

  private applyTheme() {
    const root = document.documentElement;
    if (this.theme === 'system') root.removeAttribute('data-theme');
    else root.dataset.theme = this.theme;
  }

  get darkMode() {
    return this.theme === 'dark' || (this.theme === 'system' && this.systemTheme.matches);
  }

  setTheme(theme: Theme) {
    this.theme = theme;
    this.applyTheme();
    try { localStorage.setItem('christmas-theme', theme); } catch {}
  }

  toggleTheme() {
    const theme = this.darkMode ? 'light' : 'dark';
    if (!this.session?.user) this.setTheme(theme);
    else { this.theme = theme; this.applyTheme(); }
  }

  async ngOnInit() {
    this.applyTheme();
    await this.act(async () => {
      await this.loadSession();
      const params = new URLSearchParams(location.search);
      if (params.get('signin') === 'failed') this.error = 'SSO sign-in failed. Please try again.';
      if (params.get('link') === 'failed') this.error = 'The SSO account could not be linked. It may already be linked to a different app account.';
      if (params.get('link') === 'ok') this.notice = 'Your SSO account is linked.';
      if (location.search) history.replaceState(null, '', location.pathname);
    });
  }

  private async loadSession() {
    this.session = await api<Session>('/auth/session');
    if (this.session.user) await Promise.all([this.refreshLists(), this.loadPreferences(), this.loadTaxSettings()]);
  }

  async act(action: () => Promise<void>) {
    if (this.busy) return;
    this.error = '';
    this.notice = '';
    this.busy = true;
    try {
      await action();
    } catch (error) {
      if (error instanceof RequestError && error.status === 401 && this.session?.user) {
        this.clearData();
        this.session = { ...this.session, user: null };
      }
      this.error = error instanceof Error ? error.message : 'Something went wrong.';
    } finally {
      this.busy = false;
    }
  }

  login(username: string, password: string) {
    return this.act(async () => {
      await api('/auth/login', 'POST', { username: username.trim(), password });
      await this.loadSession();
    });
  }

  setup(username: string, password: string) {
    return this.act(async () => {
      try {
        await api('/auth/setup', 'POST', { username, password });
      } catch (error) {
        if (error instanceof RequestError && error.status === 409) await this.loadSession();
        throw error;
      }
      await this.loadSession();
    });
  }

  accountAction(action: AccountAction) {
    switch (action) {
      case 'theme': return this.toggleTheme();
      case 'logout': return this.logout();
      case 'settings': return this.openSettings();
      case 'admin': return this.openAdmin();
      case 'home': this.screen = 'home'; this.tab = 'lists'; return this.chooseYear(this.year);
      case 'compare': return this.switchView('compare');
      case 'checklist': return this.switchView('checklist');
    }
  }

  private async loadPreferences() {
    this.accountPreferences = await api<AccountPreferences>('/account/preferences');
    if (this.accountPreferences.theme) this.setTheme(this.accountPreferences.theme);
    this.avatarUrl = this.accountPreferences.hasAvatar ? '/api/account/avatar?v=' + Date.now() : '';
  }

  private async loadTaxSettings() {
    this.taxSettings = await api<TaxSettings>('/account/tax');
  }

  openTaxSettings() {
    this.settingsTab = 'tax';
    this.error = '';
    this.notice = '';
    const rate = this.taxSettings?.ratePpm;
    this.taxRate = rate == null ? null : rate / 10000;
  }

  saveTaxSettings() {
    return this.act(async () => {
      const rate = this.taxRate;
      const ratePpm = rate === null ? null : Math.round(rate * 10000);
      if (ratePpm !== null && (ratePpm < 0 || ratePpm > 1000000)) throw new Error('Enter a rate between 0% and 100%.');
      await api('/account/tax', 'PUT', {ratePpm});
      await this.loadTaxSettings();
      this.notice = 'Sales tax settings saved.';
    });
  }

  changeGiftPrice(gift: GiftDraft, price: number | null) {
    gift.price = price;
    this.addedTax = undefined;
  }

  addTaxToGift(gift: GiftDraft) {
    const ratePpm = this.taxSettings?.ratePpm;
    if (ratePpm == null || gift.price === null || this.addedTax) return;
    this.error = '';
    const cents = Math.round(gift.price * 100);
    if (cents < 0 || Math.abs(gift.price * 100 - cents) > 0.000001) {
      this.error = 'Enter a nonnegative price with at most two decimal places.';
      return;
    }
    const tax = Math.floor((cents * ratePpm + 500000) / 1000000);
    if (cents + tax > 100000000) {
      this.error = 'The price including tax exceeds the maximum gift price.';
      return;
    }
    this.addedTax = { before: gift.price, cents: tax, ratePpm };
    gift.price = (cents + tax) / 100;
  }

  undoGiftTax(gift: GiftDraft) {
    if (!this.addedTax) return;
    gift.price = this.addedTax.before;
    this.addedTax = undefined;
  }

  openSettings() {
    this.screen = 'settings';
    this.settingsTab = 'general';
    this.selectedTheme = this.accountPreferences?.theme ?? this.theme;
    this.error = '';
    this.notice = '';
  }

  saveTheme() {
    return this.act(async () => {
      await api('/account/theme', 'PUT', {theme: this.selectedTheme});
      await this.loadPreferences();
      this.notice = 'Settings saved.';
    });
  }

  openAccountModal(modal: 'username' | 'password' | 'avatar' | 'user' | 'sso') {
    if (modal === 'sso') {
      return this.act(async () => {
        this.loginSettings = await api<LoginSettings>('/admin/login');
        this.clientSecret = '';
        this.accountModal = modal;
      });
    }
    this.error = '';
    this.notice = '';
    this.profileUsername = this.session?.user?.username ?? '';
    this.currentPassword = '';
    this.nextPassword = '';
    this.confirmPassword = '';
    this.avatarFile = undefined;
    this.accountModal = modal;
  }

  confirmDeleteUser(user: AdminUser) {
    if (user.admin) return;
    this.error = '';
    this.notice = '';
    this.userToDelete = user;
    this.accountModal = 'delete-user';
  }

  deleteUser() {
    const user = this.userToDelete;
    if (!user || user.admin) return;
    return this.act(async () => {
      await api('/admin/users/' + user.id, 'DELETE', { username: user.username });
      this.adminUsers = this.adminUsers.filter(item => item.id !== user.id);
      this.dismissAccountModal();
      this.notice = user.username + ' was deleted.';
    });
  }

  dismissAccountModal() {
    this.accountModal = null;
    this.userToDelete = undefined;
    this.currentPassword = '';
    this.nextPassword = '';
    this.confirmPassword = '';
    this.clientSecret = '';
    this.avatarFile = undefined;
    this.error = '';
    this.notice = '';
  }

  saveUsername() {
    return this.act(async () => {
      await api('/account/username', 'PUT', {username: this.profileUsername, password: this.currentPassword});
      await this.loadSession();
      this.dismissAccountModal();
      this.notice = 'Username updated.';
    });
  }

  savePassword() {
    return this.act(async () => {
      if (this.nextPassword !== this.confirmPassword) throw new Error('The new passwords do not match.');
      await api('/account/password', 'PUT', {current: this.currentPassword, password: this.nextPassword});
      this.clearData();
      if (this.session) this.session = { ...this.session, user: null };
      this.notice = 'Password updated. Sign in with your new password.';
    });
  }

  chooseAvatar(event: Event) {
    this.avatarFile = (event.target as HTMLInputElement).files?.[0];
  }

  saveAvatar() {
    const file = this.avatarFile;
    if (!file) return;
    return this.act(async () => {
      if (file.size > 8 * 1024 * 1024) throw new Error('Choose an image under 8 MB.');
      const image = await createImageBitmap(file).catch(() => { throw new Error('Choose a supported image.'); });
      const canvas = document.createElement('canvas');
      canvas.width = canvas.height = 128;
      const context = canvas.getContext('2d');
      if (!context) { image.close(); throw new Error('Could not prepare the avatar.'); }
      const size = Math.min(image.width, image.height);
      context.fillStyle = '#fff';
      context.fillRect(0, 0, 128, 128);
      context.drawImage(image, (image.width - size) / 2, (image.height - size) / 2, size, size, 0, 0, 128, 128);
      image.close();
      const blob = await new Promise<Blob | null>(resolve => canvas.toBlob(resolve, 'image/jpeg', .85));
      if (!blob) throw new Error('Could not prepare the avatar.');
      const response = await fetch('/api/account/avatar', {method:'PUT', body:blob});
      if (!response.ok) throw new RequestError('Could not save the avatar.', response.status);
      await this.loadPreferences();
      this.dismissAccountModal();
      this.notice = 'Avatar updated.';
    });
  }

  removeAvatar() {
    return this.act(async () => {
      await api('/account/avatar', 'DELETE');
      await this.loadPreferences();
      this.dismissAccountModal();
      this.notice = 'Avatar removed.';
    });
  }

  openAdmin() {
    if (!this.session?.user?.admin) return;
    return this.act(async () => {
      [this.adminUsers, this.loginSettings] = await Promise.all([
        api<AdminUser[]>('/admin/users'), api<LoginSettings>('/admin/login')
      ]);
      this.screen = 'admin';
      this.adminTab = 'users';
    });
  }

  saveAdmin() {
    const settings = this.loginSettings;
    if (!settings) return;
    return this.act(async () => {
      const { revision, password, enabled, autoRegister, name, issuer, clientId } = settings;
      await api('/admin/login', 'PUT', { revision, password, enabled, autoRegister, name, issuer, clientId,
        clientSecret: this.clientSecret });
      this.clientSecret = '';
      this.session = await api<Session>('/auth/session');
      this.loginSettings = await api<LoginSettings>('/admin/login');
      this.dismissAccountModal();
      this.notice = 'Sign-in settings saved.';
    });
  }

  testProvider() {
    const issuer = this.loginSettings?.issuer;
    if (!issuer) return;
    return this.act(async () => {
      await api('/admin/login/test', 'POST', { issuer });
      this.notice = 'OIDC discovery succeeded.';
    });
  }

  createUser(form: HTMLFormElement, username: string, password: string) {
    return this.act(async () => {
      await api('/admin/users', 'POST', { username, password });
      form.reset();
      this.adminUsers = await api<AdminUser[]>('/admin/users');
      this.dismissAccountModal();
      this.notice = 'User created.';
    });
  }

  logout() {
    return this.act(async () => {
      await api('/auth/logout', 'POST');
      this.clearData();
      if (this.session) this.session = { ...this.session, user: null };
    });
  }

  linkOIDC() {
    return this.act(async () => {
      const { url } = await api<{ url: string }>('/auth/oidc/link', 'POST', { password: this.linkPassword });
      this.linkPassword = '';
      location.assign(url);
    });
  }

  private clearData() {
    this.tasks = [];
    this.taskName = '';
    this.taskYearly = true;
    this.removingTask = undefined;
    this.checklistYear = this.currentYear;
    this.totalsVisible = false;
    this.dismissAccountModal();
    this.listOptionsOpen = false;
    this.listOptionsTrigger = undefined;
    this.pendingRecipientJump = undefined;
    this.loginSettings = undefined;
    this.adminUsers = [];
    this.accountPreferences = undefined;
    this.taxSettings = undefined;
    this.taxRate = null;
    this.avatarUrl = '';
    this.screen = 'home';
    this.lists = [];
    this.groups = [];
    this.recipients = [];
    this.comparison = [];
    this.compareOwner = '';
    this.linking = false;
    this.linkPassword = '';
    this.tab = 'lists';
    this.year = this.currentYear;
    this.list = undefined;
    this.gifts = [];
    this.closeEditors();
  }

  get years(): number[] {
    return [...new Set([this.currentYear, ...this.lists.map(list => list.year)])].sort((a, b) => b - a);
  }

  get ownedLists() { return this.lists.filter(list => list.year === this.year && list.role === 'owner'); }
  get sharedLists() { return this.lists.filter(list => list.role !== 'owner'); }
  get owners() { return [...new Set(this.lists.map(list => list.owner))]; }
  get hasOpenModal() { return !!this.pendingMerge || !!this.historyEvents || !!this.removingTask || this.creating || this.sharing || !!this.openedBundle || !!this.draft || this.linking || this.accountModal !== null || this.listOptionsOpen; }

  switchView(view: HomeTab) {
    this.screen = 'home';
    if (view === 'checklist') {
      this.closeEditors();
      this.tab = view;
      return this.loadChecklist(this.year);
    }
    if (view === 'compare') return this.showComparison();
    this.tab = 'lists';
    return this.chooseYear(this.year);
  }

  openListOptions(trigger?: HTMLElement) {
    this.listOptionsTrigger = trigger;
    this.listOptionsOpen = true;
  }

  closeListOptions() {
    if (!this.listOptionsOpen) return;
    this.listOptionsOpen = false;
    const jump = this.pendingRecipientJump;
    this.pendingRecipientJump = undefined;
    if (jump != null) {
      // The options dialog locks page scroll while open, so jump only once it is gone.
      this.afterOptionsClosed(() => {
        const heading = document.getElementById('recipient-' + jump);
        heading?.closest('section')?.scrollIntoView({block: 'start'});
        heading?.focus({preventScroll: true});
      });
      return;
    }
    const trigger = this.listOptionsTrigger;
    this.afterOptionsClosed(() => trigger?.focus());
  }

  // rAF alone never runs while the document is hidden, so also resume on the next
  // visibilitychange when the tab or window is in the background at close time.
  private afterOptionsClosed(action: () => void) {
    const run = () => requestAnimationFrame(action);
    if (document.visibilityState === 'visible') run();
    else document.addEventListener('visibilitychange', () => {
      if (document.visibilityState === 'visible') run();
    }, { once: true });
  }

  jumpFromOptions(picker: HTMLSelectElement) {
    if (!picker.value) return;
    this.pendingRecipientJump = Number(picker.value);
    picker.value = '';
    this.closeListOptions();
  }

  // Fully close the options surface before launching another dialog so modals never stack.
  openShareFromOptions() {
    const trigger = this.listOptionsTrigger;
    this.listOptionsOpen = false;
    return this.showSharing(trigger);
  }

  openCreateGroupFromOptions() {
    const trigger = this.listOptionsTrigger;
    this.listOptionsOpen = false;
    this.openCreateGroup(trigger);
  }

  closeLink() { this.linking = false; this.linkPassword = ''; this.error = ''; }
  closeCreateGroup() { this.creating = false; this.newGroup = ''; this.newGroupId = 0; this.error = ''; this.restoreToolbarFocus(); }
  closeSharing() { this.sharing = false; this.error = ''; this.notice = ''; this.restoreToolbarFocus(); }
  closeGift() { this.addedTax = undefined; this.draft = undefined; this.deleting = undefined; this.error = ''; }

  openCreateGroup(trigger?: HTMLElement) {
    this.toolbarReturnTarget = trigger;
    this.creating = true;
  }

  // The native dialog cannot restore focus once Angular removes it, so return focus to the
  // toolbar control that opened it while it is still reachable.
  private restoreToolbarFocus() {
    const trigger = this.toolbarReturnTarget;
    this.toolbarReturnTarget = undefined;
    if (!trigger) return;
    requestAnimationFrame(() => trigger.focus());
  }

  get canEdit() { return this.list && this.list.role !== 'viewer'; }

  private async refreshLists(preferred?: number, preferredGroup?: { id: number; owner: string }) {
    [this.lists, this.groups, this.recipients] = await Promise.all([
      api<GiftList[]>('/lists'), api<Group[]>('/groups'), api<Group[]>('/recipients')
    ]);
    const destination = preferredGroup && this.lists.find(
      list => list.groupId === preferredGroup.id && list.owner === preferredGroup.owner && list.year === this.year
    );
    const candidate = destination ?? this.lists.find(list => list.id === (preferred ?? this.list?.id) && list.year === this.year)
      ?? this.ownedLists[0] ?? this.sharedLists.find(list => list.year === this.year);
    await this.openList(candidate);
  }

  private closeEditors() {
    this.pendingMerge = undefined;
    this.historyEvents = undefined;
    this.editingBundle = false;
    this.openedBundle = undefined;
    this.stopSelecting();
    this.endRecipientDrag();
    this.endGiftDrag();
    this.orderMessage = '';
    const hadToolbarDialog = this.sharing || this.creating;
    this.sharing = false;
    this.shares = [];
    this.shareDraft = { username: '', role: 'viewer' };
    this.creating = false;
    this.newGroup = '';
    this.newGroupId = 0;
    this.draft = undefined;
    this.deleting = undefined;
    if (hadToolbarDialog) this.restoreToolbarFocus();
  }

  async chooseYear(year: number) {
    return this.act(async () => {
      this.year = year;
      await this.refreshLists();
    });
  }

  get groupChoices() { return [...this.ownedLists, ...this.sharedLists]; }

  dismissGroupMenuOutside(switcher: HTMLElement, target: EventTarget | null) {
    if (this.groupMenuOpen && target instanceof Node && !switcher.contains(target)) this.groupMenuOpen = false;
  }

  selectList(list: GiftList) {
    if (list.id === this.list?.id) return;
    return this.act(async () => {
      this.year = list.year;
      await this.openList(list);
    });
  }

  private async openList(list?: GiftList) {
    this.closeEditors();
    this.list = list;
    this.gifts = [];
    this.recipientGroups = [];
    if (list) {
      const path = '/lists/' + list.id;
      [this.gifts, this.recipientGroups] = await Promise.all([
        api<Gift[]>(path + '/gifts'),
        list.role === 'viewer' ? Promise.resolve([]) : api<Placement[]>(path + '/recipient-groups')
      ]);
    }
  }

  createList() {
    return this.act(async () => {
      if (!this.newGroupId) {
        const name = this.newGroup.trim();
        if (!name) throw new Error('Enter a group name.');
        const existing = this.groups.find(group => group.name.toLowerCase() === name.toLowerCase());
        this.newGroupId = existing?.id ?? (await api<Group>('/groups', 'POST', { name })).id;
      }
      const newList = await api<GiftList>('/lists', 'POST', { groupId: this.newGroupId, year: this.year });
      await this.refreshLists(newList.id);
    });
  }

  get gifts() { return this.listGifts; }

  set gifts(rows: Gift[]) {
    this.listGifts = rows;
    this.progress = this.giftProgress(rows);
    const sections = new Map<number, (typeof this.giftSections)[number]>();
    for (const gift of rows) {
      if (!sections.has(gift.recipientId)) {
        sections.set(gift.recipientId, { id: gift.recipientId, name: gift.recipient, gifts: [], rows: [], ornament: 0 });
      }
      sections.get(gift.recipientId)!.gifts.push(gift);
    }
    this.giftSections = [...sections.values()];
    // Keep each child's color and ornament when the cards move.
    const alphabetical = [...this.giftSections].sort((a, b) => a.name.localeCompare(b.name));
    alphabetical.forEach((section, index) => {
      section.ornament = index % 6;
      section.rows = this.giftRows(section.gifts);
    });
  }

  // The API keeps joined items consecutive. Use the first ID for selection and
  // drag operations, but keep the original items for editing and bulk updates.
  private giftRows(gifts: Gift[]): GiftRow[] {
    const rows: GiftRow[] = [];
    for (let start = 0; start < gifts.length;) {
      const gift = gifts[start];
      let end = start + 1;
      while (gift.bundleId && gifts[end]?.bundleId === gift.bundleId) end++;
      const items = gifts.slice(start, end);
      const missing = this.unpriced(items);
      rows.push({
        gift, items, name: items.map(item => item.name).join(' + '),
        status: items.every(item => item.status === gift.status) ? gift.status : 'Mixed',
        giver: items.every(item => item.giver === gift.giver) ? gift.giver : 'Multiple',
        price: missing === items.length ? null : this.total(items),
        hasStocking: items.some(item => this.isStocking(item)),
        partial: missing > 0 && missing < items.length
      });
      start = end;
    }
    return rows;
  }

  cancelBundleEdit() {
    this.editingBundle = false;
    this.changes = new GiftChanges();
    this.error = '';
  }

  closeBundle() {
    this.openedBundle = undefined;
    this.cancelBundleEdit();
  }

  startRecipientDrag(event: DragEvent, id: number) {
    if (!event.dataTransfer || !this.canEdit || this.busy || this.selecting) return;
    this.draggedRecipient = id;
    event.dataTransfer.effectAllowed = 'move';
    event.dataTransfer.setData('text/plain', String(id));
  }

  hoverRecipient(event: DragEvent, id: number) {
    if (this.draggedRecipient == null) return;
    this.recipientTarget = id === this.draggedRecipient ? undefined : id;
    if (this.recipientTarget != null) event.preventDefault();
  }

  startRecipientTouch(event: PointerEvent, id: number) {
    if (event.pointerType === 'mouse' || !event.isPrimary || this.busy || !this.canEdit) return;
    event.preventDefault();
    (event.currentTarget as HTMLElement).setPointerCapture(event.pointerId);
    this.recipientPointer = event.pointerId;
    this.draggedRecipient = id;
  }

  hoverRecipientTouch(event: PointerEvent) {
    if (this.recipientPointer !== event.pointerId) return;
    const card = document.elementFromPoint(event.clientX, event.clientY)?.closest<HTMLElement>('[data-recipient-id]');
    const id = Number(card?.dataset.recipientId);
    this.recipientTarget = id && id !== this.draggedRecipient ? id : undefined;
  }

  endRecipientTouch(event: PointerEvent) {
    if (this.recipientPointer !== event.pointerId) return;
    this.hoverRecipientTouch(event);
    const position = this.giftSections.findIndex(section => section.id === this.recipientTarget);
    const id = this.draggedRecipient;
    this.endRecipientDrag();
    if (id != null && position >= 0) return this.moveRecipient(id, position);
  }

  reorderRecipientKey(event: KeyboardEvent, id: number, position: number) {
    const step = ['ArrowLeft', 'ArrowUp'].includes(event.key) ? -1 : ['ArrowRight', 'ArrowDown'].includes(event.key) ? 1 : 0;
    if (step) {
      event.preventDefault();
      return this.moveRecipient(id, position + step);
    }
  }

  endRecipientDrag() {
    this.recipientPointer = undefined;
    this.draggedRecipient = undefined;
    this.recipientTarget = undefined;
  }

  dropRecipient(event: DragEvent, position: number) {
    if (this.draggedRecipient == null) return;
    event.preventDefault();
    const id = this.draggedRecipient;
    this.endRecipientDrag();
    return this.moveRecipient(id, position);
  }

  moveRecipient(id: number, position: number) {
    if (!this.list || !this.canEdit || this.busy) return;
    const sections = [...this.giftSections];
    const from = sections.findIndex(section => section.id === id);
    if (from < 0 || from === position || position < 0 || position >= sections.length) return;
    const [moved] = sections.splice(from, 1);
    sections.splice(position, 0, moved);
    const path = '/lists/' + this.list.id;
    return this.act(async () => {
      await api(path + '/recipient-order', 'PUT', { ids: sections.map(section => section.id) });
      this.gifts = await api<Gift[]>(path + '/gifts');
      this.orderMessage = `${moved.name} moved to position ${position + 1} of ${sections.length}.`;
    });
  }

  get recipientNames() {
    const names = this.list?.role === 'owner' ? this.recipients.map(recipient => recipient.name) : [];
    return [...new Set([...names, ...this.recipientGroups.map(item => item.recipient),
      ...this.gifts.map(gift => gift.recipient)])].sort((a,b) => a.localeCompare(b));
  }

  get destinationGroups(): Group[] {
    const list = this.list;
    if (!list) return [];
    if (list.role === 'owner') return this.groups;
    return this.lists.filter(item => item.owner === list.owner && item.year === list.year && item.role !== 'viewer')
      .map(item => ({id: item.groupId, name: item.group}));
  }

  selectRecipient(placement: GiftRecipient, name: string | null) {
    placement.newRecipient = name === null;
    this.changeRecipient(placement, name ?? '');
  }

  changeRecipient(placement: GiftRecipient, recipient: string) {
    placement.recipient = recipient;
    if (placement.groupChosen) return;
    const namesMatch = (name: string) => name.toLowerCase() === recipient.trim().toLowerCase();
    const groups = this.recipientGroups.filter(item => namesMatch(item.recipient));
    const current = this.list?.groupId ?? 0;
    placement.groupId = groups.length === 1 ? groups[0].groupId : current;
  }

  addRecipient(gift: GiftDraft) {
    if (gift.recipients.length >= 20) return;
    gift.recipients.push({recipient: '', groupId: this.list?.groupId ?? 0, groupChosen: false});
    const index = gift.recipients.length;
    requestAnimationFrame(() => document.getElementById('gift-recipient-' + index)?.focus());
  }

  isStocking(gift: { category: string }) { return gift.category.trim().toLowerCase() === 'stocking'; }

  toggleStocking(gift: GiftDraft) { gift.category = this.isStocking(gift) ? '' : 'Stocking'; }

  stopSelecting() {
    this.selecting = false;
    this.selectedGifts.clear();
    this.changes = new GiftChanges();
  }

  toggleSelection(rows: GiftRow[], checked: boolean) {
    for (const { gift } of rows) {
      if (checked) this.selectedGifts.add(gift.id);
      else this.selectedGifts.delete(gift.id);
    }
  }

  selectedCount(rows: GiftRow[]) {
    return rows.filter(({ gift }) => this.selectedGifts.has(gift.id)).length;
  }

  applyChanges() {
    if (!this.list || !this.canEdit || !this.changes.valid) return;
    const bundle = this.openedBundle;
    const rows = bundle ? [bundle] : this.giftSections.flatMap(section => section.rows)
      .filter(row => this.selectedGifts.has(row.gift.id));
    if (!rows.length) return;
    const ids = rows.flatMap(row => row.items.map(item => item.id));
    const path = '/lists/' + this.list.id + '/gifts';
    return this.act(async () => {
      await api(path, 'PATCH', { ids, bundleId: bundle?.gift.bundleId, ...this.changes.patch });
      this.gifts = await api<Gift[]>(path);
      if (bundle) {
        this.cancelBundleEdit();
        this.openedBundle = this.giftSections.flatMap(section => section.rows)
          .find(row => row.gift.bundleId === bundle.gift.bundleId);
      } else {
        this.stopSelecting();
        this.orderMessage = `${rows.length} ${rows.length === 1 ? 'gift' : 'gifts'} updated.`;
      }
    });
  }

  autoNumbered(status: GiftStatus) {
    return milestones.some(stage => stage === status);
  }

  changeGiver(gift: GiftDraft, value: string) {
    this.customGiver = value === 'other';
    gift.giver = this.customGiver ? '' : value;
  }

  editGift(gift?: Gift, recipient = '') {
    this.openedBundle = undefined;
    this.customGiver = !!gift?.giver && !this.givers.includes(gift.giver);
    this.addedTax = undefined;
    this.deleting = undefined;
    this.draft = {
      id: gift?.id, name: gift?.name ?? '', status: gift?.status ?? 'Idea',
      price: gift?.priceCents == null ? null : gift.priceCents / 100,
      giver: gift?.giver ?? '', category: gift?.category ?? '', notes: gift?.notes ?? '',
      giftNumber: gift?.numbered ? gift.manualGiftNumber ?? '' : gift?.giftNumber ?? '',
      recipients: [{recipient: gift?.recipient ?? recipient, groupId: this.list?.groupId ?? 0, groupChosen: false}],
      distribution: 'split'
    };
  }

  sameGift(a: Gift, b: Gift) {
    return a.id === b.id || (!!a.bundleId && a.bundleId === b.bundleId);
  }

  get combination() {
    if (this.selectedGifts.size !== 2) return undefined;
    const [target, gift] = this.gifts.filter(item => this.selectedGifts.has(item.id));
    if (!gift || gift.recipientId !== target.recipientId || this.sameGift(gift, target)) return undefined;
    return { gift, target };
  }

  separateGift(gift: Gift) {
    if (!this.list || !this.canEdit || !gift.bundleId) return;
    const path = '/lists/' + this.list.id + '/gifts';
    return this.act(async () => {
      await api(path + '/' + gift.id + '/bundle', 'DELETE');
      this.closeBundle();
      this.gifts = await api<Gift[]>(path);
      this.orderMessage = 'Items separated.';
    });
  }

  startGiftDrag(event: DragEvent, gift: Gift) {
    if (!this.canEdit || this.busy || !event.dataTransfer) {
      event.preventDefault();
      return;
    }
    this.draggedGift = gift;
    event.dataTransfer.effectAllowed = 'move';
    event.dataTransfer.setData('text/plain', String(gift.id));
  }

  hoverGift(event: DragEvent, target: Gift) {
    if (!this.markGiftDrop(target, event.currentTarget as HTMLElement, event.clientY)) return;
    event.preventDefault();
    if (event.dataTransfer) event.dataTransfer.dropEffect = 'move';
  }

  private markGiftDrop(target: Gift, row: HTMLElement, pointerY: number) {
    if (!this.draggedGift || this.sameGift(this.draggedGift, target) ||
        this.draggedGift.recipientId !== target.recipientId || this.busy) {
      this.dropTarget = undefined;
      return false;
    }
    const bounds = row.getBoundingClientRect();
    const fraction = (pointerY - bounds.top) / bounds.height;
    const mode = fraction < .28 ? 'before' : fraction > .72 ? 'after' : 'combine';
    this.dropTarget = { id: target.id, mode };
    return true;
  }

  dropGift(event: DragEvent, target: Gift) {
    if (!this.markGiftDrop(target, event.currentTarget as HTMLElement, event.clientY)) {
      this.endGiftDrag();
      return;
    }
    event.preventDefault();
    return this.finishGiftDrop();
  }

  startTouchDrag(event: PointerEvent, gift: Gift) {
    if (event.pointerType === 'mouse' || !event.isPrimary || !this.canEdit || this.busy) return;
    event.preventDefault();
    (event.currentTarget as HTMLElement).setPointerCapture(event.pointerId);
    this.touchPointer = event.pointerId;
    this.draggedGift = gift;
  }

  hoverTouchGift(event: PointerEvent) {
    if (this.touchPointer !== event.pointerId) return;
    const row = document.elementFromPoint(event.clientX, event.clientY)?.closest<HTMLElement>('tr[data-gift-id]');
    const target = row && this.gifts.find(gift => gift.id === Number(row.dataset.giftId));
    if (row && target) this.markGiftDrop(target, row, event.clientY);
    else this.dropTarget = undefined;
  }

  endTouchDrag(event: PointerEvent) {
    if (this.touchPointer !== event.pointerId) return;
    this.hoverTouchGift(event);
    return this.finishGiftDrop();
  }

  cancelTouchDrag(event: PointerEvent) {
    if (this.touchPointer === event.pointerId) this.endGiftDrag();
  }

  private finishGiftDrop() {
    const gift = this.draggedGift;
    const drop = this.dropTarget;
    const target = this.gifts.find(row => row.id === drop?.id);
    this.endGiftDrag();
    if (gift && drop && target) return this.moveGift(gift, target, drop.mode);
  }

  endGiftDrag() {
    this.touchPointer = undefined;
    this.draggedGift = undefined;
    this.dropTarget = undefined;
  }

  reorderWithKey(event: KeyboardEvent, gift: Gift) {
    if (event.key !== 'ArrowUp' && event.key !== 'ArrowDown') return;
    event.preventDefault();
    return this.moveGiftByOffset(gift.id, event.key === 'ArrowUp' ? -1 : 1);
  }

  private adjacentGift(gift: Gift, offset: -1 | 1) {
    const rows = this.giftSections.find(section => section.id === gift.recipientId)?.rows ?? [];
    const index = rows.findIndex(row => this.sameGift(row.gift, gift));
    return index < 0 ? undefined : rows[index + offset]?.gift;
  }

  moveGiftByOffset(id: number, offset: -1 | 1) {
    const gift = this.gifts.find(gift => gift.id === id);
    if (!gift) return;
    const target = this.adjacentGift(gift, offset);
    if (target) return this.moveGift(gift, target, offset === 1 ? 'after' : 'before');
  }

  get editingGift() {
    return this.gifts.find(gift => gift.id === this.draft?.id);
  }

  showHistory(trigger: HTMLElement) {
    const list = this.list;
    if (!list || this.busy) return;
    this.groupMenuOpen = false;
    this.toolbarReturnTarget = trigger;
    this.historyEvents = [];
    return this.act(async () => {
      this.historyEvents = await api<GiftEvent[]>('/lists/' + list.id + '/history');
    });
  }

  closeHistory() {
    this.historyEvents = undefined;
    this.error = '';
    this.restoreToolbarFocus();
  }

  moveGift(gift: Gift, target: Gift, mode: DropMode) {
    if (!this.canEdit || this.busy || gift.recipientId !== target.recipientId || this.sameGift(gift, target)) return;
    if (mode === 'combine') {
      this.error = '';
      const members = (row: Gift) => this.gifts.filter(item => this.sameGift(item, row));
      this.pendingMerge = { gift, target, items: [...members(target), ...members(gift)] };
      return;
    }
    return this.saveMove(gift, target, mode);
  }

  confirmMerge() {
    const merge = this.pendingMerge;
    if (!merge) return;
    return this.saveMove(merge.gift, merge.target, 'combine', merge.items.map(item => item.id));
  }

  private saveMove(gift: Gift, target: Gift, mode: DropMode, expectedIds?: number[]) {
    const list = this.list;
    if (!list || !this.canEdit || gift.recipientId !== target.recipientId || this.sameGift(gift, target)) return;
    this.orderMessage = '';
    return this.act(async () => {
      const path = '/lists/' + list.id + '/gifts';
      try {
        await api(path + '/' + gift.id + '/order', 'PUT', { targetId: target.id, after: mode === 'after', combine: mode === 'combine', expectedIds });
        this.pendingMerge = undefined;
      } catch (error) {
        if (error instanceof RequestError && (error.status === 404 || error.status === 409)) {
          this.pendingMerge = undefined;
          this.stopSelecting();
          this.gifts = await api<Gift[]>(path);
        }
        throw error;
      }
      this.gifts = await api<Gift[]>(path);
      if (mode === 'combine') {
        this.stopSelecting();
        this.orderMessage = `${gift.name} and ${target.name} combined into one gift.`;
      } else {
        const siblings = this.giftSections.find(section => section.id === gift.recipientId)?.rows ?? [];
        const position = siblings.findIndex(row => this.sameGift(row.gift, gift)) + 1;
        this.orderMessage = `${gift.name} moved to position ${position} of ${siblings.length}.`;
      }
    });
  }

  get missingRecipient() {
    return this.draft?.recipients.some(item => !item.recipient.trim());
  }

  saveGift() {
    const draft = this.draft;
    const list = this.list;
    if (!draft || !list || this.missingRecipient) return;
    return this.act(async () => {
      const { id, price, recipients, ...details } = draft;
      const cents = price === null ? null : Math.round(price * 100);
      if (price !== null && Math.abs(price * 100 - cents!) > 0.000001) throw new Error('Enter a price with at most two decimal places.');
      const path = '/lists/' + list.id + '/gifts';
      await api(id ? path + '/' + id : path, id ? 'PUT' : 'POST', { ...details, priceCents: cents,
        recipients: recipients.map(({recipient, groupId}) => ({recipient, groupId})) });
      const moved = recipients[0].groupId !== list.groupId;
      await this.refreshLists(list.id, moved ? {id: recipients[0].groupId, owner: list.owner} : undefined);
      if (moved) this.notice = 'Gift moved to ' + this.list?.group + '.';
    });
  }

  deleteGift(gift: Gift) {
    const list = this.list;
    if (!list) return;
    return this.act(async () => {
      await api('/lists/' + list.id + '/gifts/' + gift.id, 'DELETE');
      this.closeGift();
      this.gifts = await api<Gift[]>('/lists/' + list.id + '/gifts');
    });
  }

  showSharing(trigger?: HTMLElement) {
    const list = this.list;
    if (!list) return;
    if (this.sharing) { this.sharing = false; return; }
    return this.act(async () => {
      this.shares = await api<Share[]>('/lists/' + list.id + '/shares');
      this.toolbarReturnTarget = trigger;
      this.sharing = true;
    });
  }

  saveShare() {
    const list = this.list;
    if (!list) return;
    return this.act(async () => {
      const path = '/lists/' + list.id + '/shares';
      await api(path, 'PUT', this.shareDraft);
      this.shares = await api<Share[]>(path);
      this.shareDraft = { username: '', role: 'viewer' };
      this.notice = 'Sharing updated.';
    });
  }

  revokeShare(username: string) {
    const list = this.list;
    if (!list) return;
    return this.act(async () => {
      await api('/lists/' + list.id + '/shares/' + encodeURIComponent(username), 'DELETE');
      this.shares = this.shares.filter(share => share.username !== username);
      this.notice = 'Access removed.';
    });
  }

  get completedTasks() { return this.tasks.filter(task => task.done).length; }

  loadChecklist(year: number) {
    this.tasks = [];
    this.checklistYear = year;
    return this.act(async () => {
      this.tasks = await api<ChecklistTask[]>('/checklist/' + year);
    });
  }

  addTask(field: HTMLInputElement) {
    const name = this.taskName.trim();
    if (!name) return;
    return this.act(async () => {
      const task = await api<ChecklistTask>('/checklist/' + this.checklistYear, 'POST', { name, yearly: this.taskYearly });
      this.tasks.push(task);
      this.taskName = '';
      requestAnimationFrame(() => field.focus());
    });
  }

  toggleTask(task: ChecklistTask, checkbox: HTMLInputElement) {
    const done = checkbox.checked;
    task.done = done;
    return this.act(async () => {
      try {
        await api('/checklist/' + this.checklistYear + '/' + task.id, 'PUT', { done });
      } catch (error) {
        task.done = checkbox.checked = !done;
        throw error;
      }
    });
  }

  removeTask(task: ChecklistTask) {
    return this.act(async () => {
      await api('/checklist/' + this.checklistYear + '/' + task.id, 'DELETE');
      this.tasks = this.tasks.filter(item => item.id !== task.id);
      this.removingTask = undefined;
    });
  }

  showComparison() {
    this.tab = 'compare';
    this.compareOwner ||= this.session?.user?.username ?? '';
    return this.loadComparison();
  }

  loadComparison() {
    this.comparison = [];
    this.compareRecipient = 0;
    return this.act(async () => {
      this.lists = await api<GiftList[]>('/lists');
      const years = [...new Set([this.leftYear, this.rightYear])];
      const lists = this.lists.filter(list => list.owner === this.compareOwner && years.includes(list.year));
      const batches = await Promise.all(lists.map(async list => ({
        year: list.year,
        gifts: await api<Gift[]>('/lists/' + list.id + '/gifts')
      })));
      const recipients = new Map<number, Comparison>();
      for (const batch of batches) {
        for (const gift of batch.gifts) {
          if (!recipients.has(gift.recipientId)) {
            recipients.set(gift.recipientId, {
              id: gift.recipientId, recipient: gift.recipient,
              years: years.map(year => ({ year, gifts: [], rows: [] }))
            });
          }
          recipients.get(gift.recipientId)!.years.find(year => year.year === batch.year)!.gifts.push(gift);
        }
      }
      for (const person of recipients.values()) {
        for (const column of person.years) column.rows = this.giftRows(column.gifts);
      }
      this.comparison = [...recipients.values()].sort((a,b) => a.recipient.localeCompare(b.recipient));
    });
  }

  get comparisonYears() { return [...new Set([this.currentYear - 1, ...this.years])].sort((a,b) => b-a); }
  get visibleComparison() { return this.comparison.filter(item => !this.compareRecipient || item.id === this.compareRecipient); }

  private countedGifts(gifts: Gift[]) {
    return gifts.filter(gift => gift.status !== 'Wish List' && !this.isStocking(gift));
  }

  private giftKey(gift: Gift) { return gift.bundleId ? 'bundle-' + gift.bundleId : gift.id; }

  giftCount(gifts: Gift[]) {
    return new Set(this.countedGifts(gifts).map(this.giftKey)).size;
  }

  private giftProgress(gifts: Gift[]) {
    const stages = new Map<string | number, number>();
    for (const gift of this.countedGifts(gifts)) {
      const key = this.giftKey(gift);
      const stage = milestones.findIndex(status => status === gift.status);
      // A bundle reaches each milestone when all its counted items have reached it.
      stages.set(key, Math.min(stages.get(key) ?? stage, stage));
    }
    const values = [...stages.values()];
    return milestones.map((label, index) => {
      const count = values.filter(stage => stage >= index).length;
      const percent = stages.size ? Math.round(100 * count / stages.size) : 0;
      return { label, count, percent, total: stages.size };
    });
  }

  total(gifts: Gift[]) { return gifts.reduce((total, gift) => total + (gift.priceCents ?? 0), 0) / 100; }
  unpriced(gifts: Gift[]) { return gifts.filter(gift => gift.priceCents === null).length; }
}

bootstrapApplication(App).catch(error => console.error(error));
