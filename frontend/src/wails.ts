export interface AccountView {
  email: string;
  hasPassword: boolean;
  hasTotp: boolean;
  status: 'pending' | 'running' | 'imported' | 'stale' | 'banned' | 'waiting_human' | 'failed';
  lastError: string;
  lastImportAt: string;
  updatedAt: string;
}

export interface LogEntry {
  time: string;
  level: 'info' | 'success' | 'warn' | 'error';
  email?: string;
  message: string;
}

export interface StateSnapshot {
  running: boolean;
  currentEmail: string;
  mode: string;
  accounts: AccountView[];
  logs: LogEntry[];
}

export interface Settings {
  cockpitExePath: string;
  cockpitCliPath: string;
  debugPort: number;
  browserPath: string;
  headless: boolean;
  skipExisting: boolean;
  autoReimport: boolean;
  autoReimportIntervalMin: number;
}

export interface CockpitHealth {
  ok: boolean;
  cdpReady: boolean;
  exePath: string;
  cliPath: string;
  exeAvailable: boolean;
  cliAvailable: boolean;
  accountCount: number;
  debugPort: number;
  error?: string;
}

export interface EnvInfo {
  cockpit: CockpitHealth;
  browserPath: string;
  dataDir: string;
}

export interface ImportTextResult {
  added: number;
  updated: number;
  skipped: number;
}

interface WailsAppAPI {
  GetState(): Promise<StateSnapshot>;
  GetSettings(): Promise<Settings>;
  SaveSettings(next: Settings): Promise<void>;
  GetEnvInfo(): Promise<EnvInfo>;
  AddAccounts(raw: string): Promise<ImportTextResult>;
  DeleteAccount(email: string): Promise<void>;
  ClearBannedAccounts(): Promise<number>;
  StartImport(): Promise<void>;
  ReimportAccount(email: string): Promise<void>;
  CheckAndReimportStale(activeRefresh: boolean): Promise<void>;
  StopTask(): Promise<void>;
  ClearLogs(): Promise<void>;
  PickExeFile(title: string): Promise<string>;
}

declare global {
  interface Window {
    go?: { main?: { App?: WailsAppAPI } };
    runtime?: {
      EventsOn(eventName: string, callback: (...data: any[]) => void): () => void;
    };
  }
}

export function getApp(): WailsAppAPI {
  const api = window.go?.main?.App;
  if (!api) {
    throw new Error('Wails runtime unavailable');
  }
  return api;
}

export function onEvent<T>(name: string, cb: (payload: T) => void): () => void {
  if (!window.runtime?.EventsOn) return () => {};
  return window.runtime.EventsOn(name, (payload: T) => cb(payload));
}
