import React, { useEffect, useMemo, useRef, useState } from 'react';
import {
  Badge,
  Button,
  Drawer,
  Form,
  Input,
  InputNumber,
  Modal,
  Popconfirm,
  Space,
  Switch,
  Table,
  Tabs,
  Tag,
  Tooltip,
  message,
} from 'antd';
import type { ColumnsType } from 'antd/es/table';
import {
  DeleteOutlined,
  FolderOpenOutlined,
  PauseCircleOutlined,
  PlayCircleOutlined,
  PlusOutlined,
  ReloadOutlined,
  SettingOutlined,
  SyncOutlined,
} from '@ant-design/icons';
import {
  AccountView,
  EnvInfo,
  LogEntry,
  Settings,
  StateSnapshot,
  getApp,
  onEvent,
} from './wails';

const STATUS_META: Record<AccountView['status'], { color: string; label: string }> = {
  pending: { color: 'default', label: '待导入' },
  running: { color: 'processing', label: '导入中' },
  imported: { color: 'success', label: '已导入' },
  stale: { color: 'warning', label: '需重导' },
  waiting_human: { color: 'orange', label: '待人工' },
  banned: { color: 'error', label: '已封禁' },
  failed: { color: 'red', label: '失败' },
};

function formatTime(iso: string): string {
  if (!iso) return '-';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  return d.toLocaleString('zh-CN', { hour12: false });
}

export default function App() {
  const [state, setState] = useState<StateSnapshot>({
    running: false,
    currentEmail: '',
    mode: '',
    accounts: [],
    logs: [],
  });
  const [env, setEnv] = useState<EnvInfo | null>(null);
  const [settings, setSettings] = useState<Settings | null>(null);
  const [activeTab, setActiveTab] = useState('accounts');
  const [search, setSearch] = useState('');

  const [addOpen, setAddOpen] = useState(false);
  const [addText, setAddText] = useState('');
  const [adding, setAdding] = useState(false);

  const [settingsOpen, setSettingsOpen] = useState(false);
  const [form] = Form.useForm<Settings>();
  const logEndRef = useRef<HTMLDivElement | null>(null);

  const refreshAll = async () => {
    try {
      const api = getApp();
      const [st, cfg, info] = await Promise.all([
        api.GetState(),
        api.GetSettings(),
        api.GetEnvInfo(),
      ]);
      setState(st);
      setSettings(cfg);
      setEnv(info);
    } catch (err) {
      message.error(String(err));
    }
  };

  useEffect(() => {
    refreshAll();
    const offState = onEvent<StateSnapshot>('state', (snap) => {
      setState(snap);
    });
    const offLog = onEvent<LogEntry>('log', (entry) => {
      setState((prev) => ({
        ...prev,
        logs: [...prev.logs.slice(-299), entry],
      }));
    });
    return () => {
      offState();
      offLog();
    };
  }, []);

  useEffect(() => {
    if (activeTab === 'logs') {
      logEndRef.current?.scrollIntoView({ behavior: 'auto' });
    }
  }, [state.logs, activeTab]);

  const counts = useMemo(() => {
    const c = { total: state.accounts.length, imported: 0, pending: 0, abnormal: 0, banned: 0 };
    for (const a of state.accounts) {
      if (a.status === 'imported') c.imported++;
      else if (a.status === 'pending' || a.status === 'running') c.pending++;
      else if (a.status === 'banned') c.banned++;
      else c.abnormal++;
    }
    return c;
  }, [state.accounts]);

  const filteredAccounts = useMemo(() => {
    const q = search.trim().toLowerCase();
    if (!q) return state.accounts;
    return state.accounts.filter(
      (a) =>
        a.email.toLowerCase().includes(q) ||
        a.lastError.toLowerCase().includes(q) ||
        (STATUS_META[a.status]?.label || '').includes(q)
    );
  }, [state.accounts, search]);

  const handleAddAccounts = async () => {
    if (!addText.trim()) {
      message.warning('请输入账号列表');
      return;
    }
    setAdding(true);
    try {
      const res = await getApp().AddAccounts(addText);
      message.success(`新增 ${res.added} 个，更新 ${res.updated} 个`);
      setAddText('');
      setAddOpen(false);
    } catch (err) {
      message.error(String(err));
    } finally {
      setAdding(false);
    }
  };

  const handleStartImport = async () => {
    try {
      await getApp().StartImport();
    } catch (err) {
      message.error(String(err));
    }
  };

  const handleCheckReimport = async () => {
    try {
      await getApp().CheckAndReimportStale(false);
    } catch (err) {
      message.error(String(err));
    }
  };

  const handleStop = async () => {
    try {
      await getApp().StopTask();
    } catch (err) {
      message.error(String(err));
    }
  };

  const handleToggleAutoReimport = async (checked: boolean) => {
    if (!settings) return;
    const next = { ...settings, autoReimport: checked };
    try {
      await getApp().SaveSettings(next);
      setSettings(next);
      message.success(checked ? `已开启自动重导巡检 (${next.autoReimportIntervalMin} 分钟)` : '已关闭自动重导巡检');
    } catch (err) {
      message.error(String(err));
    }
  };

  const openSettings = () => {
    if (settings) {
      form.setFieldsValue(settings);
    }
    setSettingsOpen(true);
  };

  const handleSaveSettings = async () => {
    try {
      const values = await form.validateFields();
      await getApp().SaveSettings(values);
      setSettings(values);
      setSettingsOpen(false);
      const info = await getApp().GetEnvInfo();
      setEnv(info);
      message.success('设置已保存');
    } catch (err) {
      if (err && typeof err === 'object' && 'errorFields' in err) return;
      message.error(String(err));
    }
  };

  const pickFile = async (field: 'cockpitExePath' | 'cockpitCliPath' | 'browserPath', title: string) => {
    try {
      const path = await getApp().PickExeFile(title);
      if (path) {
        form.setFieldValue(field, path);
      }
    } catch (err) {
      message.error(String(err));
    }
  };

  const columns: ColumnsType<AccountView> = [
    {
      title: '账号',
      dataIndex: 'email',
      key: 'email',
      ellipsis: true,
      render: (email: string, rec) => (
        <Space size={6}>
          <span>{email}</span>
          {rec.hasTotp && <Tag color="blue">2FA</Tag>}
        </Space>
      ),
    },
    {
      title: '状态',
      dataIndex: 'status',
      key: 'status',
      width: 100,
      render: (st: AccountView['status']) => {
        const meta = STATUS_META[st] || { color: 'default', label: st };
        return <Tag color={meta.color}>{meta.label}</Tag>;
      },
    },
    {
      title: '最近导入',
      dataIndex: 'lastImportAt',
      key: 'lastImportAt',
      width: 165,
      render: (val: string) => formatTime(val),
    },
    {
      title: '状态说明',
      dataIndex: 'lastError',
      key: 'lastError',
      ellipsis: true,
      render: (val: string) =>
        val ? (
          <Tooltip title={val}>
            <span style={{ color: '#64748b' }}>{val}</span>
          </Tooltip>
        ) : (
          '-'
        ),
    },
    {
      title: '操作',
      key: 'actions',
      width: 150,
      render: (_, rec) => (
        <Space size={4}>
          <Button
            size="small"
            type="link"
            disabled={state.running || rec.status === 'banned'}
            onClick={() => getApp().ReimportAccount(rec.email).catch((e) => message.error(String(e)))}
          >
            重导
          </Button>
          <Popconfirm
            title="从本地凭据库移除该账号？"
            onConfirm={() => getApp().DeleteAccount(rec.email).catch((e) => message.error(String(e)))}
          >
            <Button size="small" type="link" danger icon={<DeleteOutlined />} disabled={state.running} />
          </Popconfirm>
        </Space>
      ),
    },
  ];

  return (
    <div className="app-shell">
      <header className="app-header">
        <div className="app-brand">
          <span>Cockpit Auto Import</span>
          {env && (
            <Tag color={env.cockpit.exeAvailable ? (env.cockpit.cdpReady ? 'success' : 'processing') : 'error'}>
              <Badge
                status={env.cockpit.cdpReady ? 'success' : env.cockpit.exeAvailable ? 'processing' : 'error'}
                style={{ marginRight: 6 }}
              />
              {env.cockpit.cdpReady
                ? `Cockpit 已连接${env.cockpit.accountCount >= 0 ? ` · ${env.cockpit.accountCount} 账号` : ''}`
                : env.cockpit.exeAvailable
                  ? 'Cockpit 已就绪'
                  : '未找到 Cockpit'}
            </Tag>
          )}
        </div>
        <Space>
          <Space size={6}>
            <span style={{ fontSize: 13, color: '#475569' }}>自动重导</span>
            <Switch
              size="small"
              checked={Boolean(settings?.autoReimport)}
              onChange={handleToggleAutoReimport}
            />
          </Space>
          <Button icon={<ReloadOutlined />} onClick={refreshAll}>
            刷新状态
          </Button>
          <Button icon={<SettingOutlined />} onClick={openSettings}>
            设置
          </Button>
        </Space>
      </header>

      <main className="app-main">
        <div className="summary-strip">
          <div className="summary-metrics">
            <span>
              本地凭据<strong>{counts.total}</strong>
            </span>
            <span>
              已导入<strong style={{ color: '#16a34a' }}>{counts.imported}</strong>
            </span>
            <span>
              待处理<strong>{counts.pending}</strong>
            </span>
            <span>
              异常/需重导<strong style={{ color: '#d97706' }}>{counts.abnormal}</strong>
            </span>
            <span>
              已封禁<strong style={{ color: '#dc2626' }}>{counts.banned}</strong>
            </span>
          </div>

          <Space wrap>
            <Button type="primary" icon={<PlusOutlined />} onClick={() => setAddOpen(true)}>
              添加账号
            </Button>
            {!state.running ? (
              <>
                <Button icon={<PlayCircleOutlined />} onClick={handleStartImport}>
                  开始导入
                </Button>
                <Button icon={<SyncOutlined />} onClick={handleCheckReimport}>
                  检测并重导异常
                </Button>
              </>
            ) : (
              <Button danger icon={<PauseCircleOutlined />} onClick={handleStop}>
                停止{state.currentEmail ? ` (${state.currentEmail})` : ''}
              </Button>
            )}
          </Space>
        </div>

        <div className="content-surface">
          <Tabs
            activeKey={activeTab}
            onChange={setActiveTab}
            tabBarExtraContent={
              activeTab === 'accounts' ? (
                <Space style={{ paddingRight: 16 }}>
                  <Input.Search
                    allowClear
                    size="small"
                    placeholder="搜索邮箱或状态"
                    value={search}
                    onChange={(e) => setSearch(e.target.value)}
                    style={{ width: 200 }}
                  />
                  {counts.banned > 0 && (
                    <Popconfirm
                      title={`移除 ${counts.banned} 个已封禁账号？`}
                      onConfirm={async () => {
                        const n = await getApp().ClearBannedAccounts();
                        message.success(`已清理 ${n} 个封禁账号`);
                      }}
                    >
                      <Button size="small" danger disabled={state.running}>
                        清理封禁
                      </Button>
                    </Popconfirm>
                  )}
                </Space>
              ) : (
                <Button
                  size="small"
                  style={{ marginRight: 16 }}
                  onClick={() => getApp().ClearLogs()}
                >
                  清空日志
                </Button>
              )
            }
            items={[
              {
                key: 'accounts',
                label: `账号队列 (${counts.total})`,
                children: (
                  <Table
                    rowKey="email"
                    size="small"
                    columns={columns}
                    dataSource={filteredAccounts}
                    pagination={{ pageSize: 50, showSizeChanger: false }}
                  />
                ),
              },
              {
                key: 'logs',
                label: `运行日志 (${state.logs.length})`,
                children: (
                  <div className="log-terminal">
                    {state.logs.length === 0 ? (
                      <div style={{ color: '#64748b' }}>暂无日志</div>
                    ) : (
                      state.logs.map((entry, idx) => (
                        <div key={idx} className="log-row">
                          <span className="log-time">[{entry.time}]</span>
                          {entry.email && <span className="log-email">[{entry.email}]</span>}
                          <span className={`log-level-${entry.level}`}>{entry.message}</span>
                        </div>
                      ))
                    )}
                    <div ref={logEndRef} />
                  </div>
                ),
              },
            ]}
          />
        </div>
      </main>

      <Modal
        title="添加账号凭据"
        open={addOpen}
        onCancel={() => setAddOpen(false)}
        onOk={handleAddAccounts}
        confirmLoading={adding}
        okText="保存并加入队列"
        width={600}
      >
        <Input.TextArea
          rows={10}
          value={addText}
          onChange={(e) => setAddText(e.target.value)}
          placeholder={'每行一个账号，支持格式：\nemail@example.com--password--2FA_SECRET\nemail@example.com---password---2FA_SECRET\nemail@example.com----password----2FA_SECRET\nemail@example.com|password|2FA_SECRET'}
        />
      </Modal>

      <Drawer
        title="设置"
        open={settingsOpen}
        onClose={() => setSettingsOpen(false)}
        width={460}
        extra={
          <Button type="primary" onClick={handleSaveSettings}>
            保存
          </Button>
        }
      >
        <Form form={form} layout="vertical">
          <Form.Item label="Cockpit Tools 程序路径" name="cockpitExePath">
            <Input
              placeholder="留空自动探测 cockpit-tools.exe"
              addonAfter={
                <FolderOpenOutlined
                  style={{ cursor: 'pointer' }}
                  onClick={() => pickFile('cockpitExePath', '选择 cockpit-tools.exe')}
                />
              }
            />
          </Form.Item>
          <Form.Item label="Cockpit CLI 路径" name="cockpitCliPath">
            <Input
              placeholder="留空自动探测 cockpit-cli-bundled.exe"
              addonAfter={
                <FolderOpenOutlined
                  style={{ cursor: 'pointer' }}
                  onClick={() => pickFile('cockpitCliPath', '选择 cockpit-cli-bundled.exe')}
                />
              }
            />
          </Form.Item>
          <Form.Item label="Chrome / Edge 浏览器路径" name="browserPath">
            <Input
              placeholder={env?.browserPath ? `自动探测: ${env.browserPath}` : '留空自动使用系统 Chrome 或 Edge'}
              addonAfter={
                <FolderOpenOutlined
                  style={{ cursor: 'pointer' }}
                  onClick={() => pickFile('browserPath', '选择 chrome.exe 或 msedge.exe')}
                />
              }
            />
          </Form.Item>
          <Form.Item label="Cockpit WebView2 调试端口" name="debugPort">
            <InputNumber min={1024} max={65535} style={{ width: '100%' }} />
          </Form.Item>
          <Form.Item label="跳过 Cockpit 中已存在的账号" name="skipExisting" valuePropName="checked">
            <Switch />
          </Form.Item>
          <Form.Item label="无头模式运行浏览器" name="headless" valuePropName="checked">
            <Switch />
          </Form.Item>
          <Form.Item label="开启后台定时自动重导" name="autoReimport" valuePropName="checked">
            <Switch />
          </Form.Item>
          <Form.Item label="自动巡检间隔（分钟）" name="autoReimportIntervalMin">
            <InputNumber min={5} max={1440} style={{ width: '100%' }} />
          </Form.Item>
          {env?.dataDir && (
            <div style={{ fontSize: 12, color: '#64748b', wordBreak: 'break-all' }}>
              加密凭据目录：{env.dataDir}
            </div>
          )}
        </Form>
      </Drawer>
    </div>
  );
}
