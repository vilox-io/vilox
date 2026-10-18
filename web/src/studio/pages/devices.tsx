import {useEffect, useState} from 'react';
import {call} from '../../api';
import {useWorkspace} from '../workspace';
import {platformLabel} from '../../studio-model';
import {Operations} from '../../operations';
import {Panel, Empty, Status, Details} from '../ui';
import type {Device, HostDiagnosis, HelperDiagnosis} from '../contracts';

function savedConnections(value: unknown) {
  if (!value || typeof value !== 'object' || !('saved' in value) || !Array.isArray(value.saved)) return [];
  return value.saved.flatMap((entry: unknown) => {
    if (!entry || typeof entry !== 'object') return [];
    const id = 'deviceId' in entry ? entry.deviceId : 'id' in entry ? entry.id : undefined;
    const target = 'target' in entry ? entry.target : 'transportId' in entry ? entry.transportId : undefined;
    return typeof id === 'string' && typeof target === 'string' ? [{id, target}] : [];
  });
}

function WirelessSetup({device, platform}: {device?: Device; platform: Device['platform']}) {
  const {run, busy} = useWorkspace();
  const [serial, setSerial] = useState(device?.id ?? ''),
    [address, setAddress] = useState(''),
    [code, setCode] = useState(''),
    [transport, setTransport] = useState<'network' | 'usb'>('network'),
    [result, setResult] = useState<unknown>();
  const connectionTransport = platform === 'android' ? 'network' : transport;
  useEffect(() => {
    setSerial(device?.id ?? '');
    setAddress('');
    setCode('');
    setTransport('network');
    setResult(undefined);
  }, [device?.id, platform]);
  const perform = (operation: string, extra: object = {}) =>
    run(
      '核验连接',
      async () => {
        const value = await call('device.connection', {platform, operation, ...extra});
        setResult(value);
        return value;
      },
      {refreshInventory: true}
    );
  return (
    <Panel title="USB 与无线接入" description="首次系统授权在设备上完成；连接成功后再检查原生执行条件。">
      <div className="form-grid">
        <label>
          设备稳定 ID
          <input
            value={serial}
            onChange={(event) => setSerial(event.target.value)}
            placeholder={platform === 'ios' ? 'iPhone UDID' : '设备序列号'}
          />
        </label>
        {platform !== 'android' && (
          <label>
            使用的传输
            <select
              value={connectionTransport}
              onChange={(event) => setTransport(event.target.value as 'network' | 'usb')}
            >
              <option value="network">网络</option>
              <option value="usb">USB</option>
            </select>
          </label>
        )}
        {platform !== 'ios' && connectionTransport === 'network' && (
          <label>
            设备 IP:连接端口
            <input
              value={address}
              onChange={(event) => setAddress(event.target.value)}
              placeholder="192.168.1.20:5555"
            />
          </label>
        )}
        {platform === 'android' && (
          <label>
            系统配对码
            <input
              type="password"
              autoComplete="off"
              value={code}
              onChange={(event) => setCode(event.target.value)}
            />
          </label>
        )}
      </div>
      <div className="inline-actions">
        <button className="secondary" disabled={Boolean(busy)} onClick={() => void perform('discover')}>
          发现连接
        </button>
        {platform === 'android' && (
          <button
            className="secondary"
            disabled={Boolean(busy) || !address || !code}
            onClick={() => {
              void perform('pair', {address, code}).finally(() => setCode(''));
            }}
          >
            完成配对
          </button>
        )}
        {platform === 'ios' && (
          <button
            className="secondary"
            disabled={Boolean(busy) || !serial}
            onClick={() => void perform('pair', {deviceId: serial})}
          >
            请求系统配对
          </button>
        )}
        <button
          className="primary"
          disabled={
            Boolean(busy) ||
            !serial ||
            (platform !== 'ios' && connectionTransport === 'network' && !address)
          }
          onClick={() =>
            void perform('connect', {
              deviceId: serial,
              transport: connectionTransport,
              ...(platform !== 'ios' && connectionTransport === 'network' ? {address} : {})
            })
          }
        >
          连接并核对身份
        </button>
      </div>
      {savedConnections(result).map((connection) => (
        <div className="result-title" key={connection.id}>
          <div>
            <strong>{connection.id}</strong>
            <small>{connection.target}</small>
          </div>
          <button
            className="secondary"
            disabled={Boolean(busy)}
            onClick={() => void perform('forget', {deviceId: connection.id})}
          >
            断开并忘记连接
          </button>
        </div>
      ))}
      {result !== undefined && <Details title="连接结果与下一步" value={result} />}
    </Panel>
  );
}

export function DevicesPage() {
  const {data, devices, deviceId, setDeviceId, selectedDevice, project, run, busy, refresh, navigate} =
    useWorkspace();
  const [platform, setPlatform] = useState<Device['platform']>(selectedDevice?.platform ?? project.platform),
    [diagnosis, setDiagnosis] = useState<HostDiagnosis>(),
    [helper, setHelper] = useState<HelperDiagnosis>();
  useEffect(() => {
    setDiagnosis(undefined);
    setHelper(undefined);
    if (selectedDevice) setPlatform(selectedDevice.platform);
  }, [deviceId]);
  const diagnose = () =>
    run('读取准备检查', async () => {
      const value = await call<HostDiagnosis>('doctor', {platform, deviceId: selectedDevice?.id});
      setDiagnosis(value);
      return value;
    });
  const helperAction = (install: boolean) =>
    run(install ? '更新手机执行端' : '检查手机执行端', async () => {
      if (!selectedDevice) throw new Error('请选择 Android 设备');
      const value = await call<HelperDiagnosis>(install ? 'helper.install' : 'helper.status', {
        deviceId: selectedDevice.id
      });
      setHelper(value);
      return value;
    });
  return (
    <div className="workflow-page">
      <div className="page-toolbar">
        <div className="segmented-control" aria-label="设备平台">
          {(['android', 'ios', 'harmony'] as const).map((value) => (
            <button
              key={value}
              className={platform === value ? 'active' : ''}
              onClick={() => {
                setPlatform(value);
                setDeviceId('');
                setDiagnosis(undefined);
              }}
            >
              {platformLabel[value]}
            </button>
          ))}
        </div>
        <button
          className="secondary"
          disabled={Boolean(busy)}
          onClick={() => void run('刷新设备', () => refresh(true))}
        >
          刷新设备
        </button>
      </div>
      <div className="devices-layout">
        <Panel title="本机设备">
          <div className="device-rows">
            {devices
              .filter((device) => device.platform === platform)
              .map((device) => (
                <button
                  key={device.id}
                  className={'device-row ' + (device.id === deviceId ? 'selected' : '')}
                  onClick={() => setDeviceId(device.id)}
                >
                  <div>
                    <strong>{device.name}</strong>
                    <small>{device.id}</small>
                    <span>
                      {device.kind === 'physical' ? '真机' : '模拟器'}
                      {device.osVersion ? ' · ' + device.osVersion : ''}
                    </span>
                  </div>
                  <Status value={device.status} />
                </button>
              ))}
          </div>
          {!devices.some((device) => device.platform === platform) && (
            <Empty title="没有可用的目标" description="接入设备或启动模拟器后刷新库存。" />
          )}
        </Panel>
        <div className="stack">
          <Panel
            title={selectedDevice?.name ?? '使用准备'}
            description={
              selectedDevice
                ? `${platformLabel[selectedDevice.platform]} · ${selectedDevice.id}`
                : '先选择设备，或读取当前平台的宿主准备条件。'
            }
          >
            <div className="inline-actions">
              <button className="primary" disabled={Boolean(busy)} onClick={() => void diagnose()}>
                检查准备条件
              </button>
              {selectedDevice?.platform === 'android' && (
                <>
                  <button
                    className="secondary"
                    disabled={Boolean(busy) || selectedDevice.status !== 'device'}
                    onClick={() => void helperAction(false)}
                  >
                    检查 Run
                  </button>
                  <button
                    className="secondary"
                    disabled={Boolean(busy) || selectedDevice.status !== 'device'}
                    onClick={() => void helperAction(true)}
                  >
                    安装 / 更新 Run
                  </button>
                  <button
                    className="secondary"
                    disabled={Boolean(busy) || selectedDevice.status !== 'device'}
                    onClick={() =>
                      void run('打开手机 Run', () =>
                        call('device.execute', {
                          operation: 'apps.launch',
                          deviceId: selectedDevice.id,
                          appId: 'dev.vilox.helper'
                        })
                      )
                    }
                  >
                    打开 Run
                  </button>
                </>
              )}
            </div>
            {diagnosis && (
              <div className="diagnosis-results">
                {diagnosis.devices.map((entry) => (
                  <section key={entry.device.id}>
                    <div className="result-title">
                      <strong>{entry.device.name}</strong>
                      <Status value={entry.readiness} />
                    </div>
                    {entry.checks.map((check) => (
                      <div className="diagnosis-row" key={check.name}>
                        <strong>{check.name}</strong>
                        <span>{check.status}</span>
                        <p>{check.detail}</p>
                      </div>
                    ))}
                    {entry.nextActions?.length > 0 && (
                      <ul>
                        {entry.nextActions.map((action) => (
                          <li key={action.id}>{action.description}</li>
                        ))}
                      </ul>
                    )}
                  </section>
                ))}
                <Details title="完整宿主检查" value={diagnosis} />
              </div>
            )}
            {helper && (
              <>
                <p className="inline-note">执行端检查已读回，实际任务仍须绑定设备会话。</p>
                <Details title="Run 健康与连接状态" value={helper} />
              </>
            )}
          </Panel>
          {selectedDevice?.kind === 'simulator' ? (
            <Panel title="模拟器接入" description="使用本机模拟器提供的连接，无需 USB 或无线配对。">
              <p className="inline-note">在检查器或运行中心选择此模拟器，再核对实际执行与清理结果。</p>
            </Panel>
          ) : (
            <WirelessSetup device={selectedDevice} platform={platform} />
          )}
        </div>
      </div>
      {Boolean(data?.debugSessions.length) && (
        <Panel title="活动设备会话" description="离开检查器会暂停画面；完成工作后在这里确认关闭与清理。">
          <div className="stack">
            {data?.debugSessions.map((session) => (
              <div className="result-title" key={session.id}>
                <div>
                  <strong>
                    {session.device.name} · {session.appId}
                  </strong>
                  <p className="inline-note">
                    {session.mode === 'inspector' ? '检查器' : '调试'} · {session.id}
                  </p>
                  {session.outcomeUnknown && (
                    <p className="warning">存在结果未知的输入，请核对设备并关闭会话。</p>
                  )}
                  {session.pendingBatch && <p>批次结算中 · {session.pendingBatch.settledSteps} 步已结束</p>}
                </div>
                <div className="inline-actions">
                  {session.mode === 'inspector' && (
                    <button
                      className="secondary"
                      disabled={Boolean(busy)}
                      onClick={() => {
                        setDeviceId(session.device.id);
                        navigate('inspect', session.id);
                      }}
                    >
                      继续检查
                    </button>
                  )}
                  <button
                    className="secondary"
                    disabled={Boolean(busy)}
                    onClick={() =>
                      void run('关闭设备会话', () =>
                        call(session.mode === 'inspector' ? 'inspector.close' : 'debug.close', {
                          sessionId: session.id
                        })
                      )
                    }
                  >
                    关闭并清理
                  </button>
                </div>
              </div>
            ))}
          </div>
        </Panel>
      )}
      {data && <Operations state={data} onChanged={() => refresh()} />}
    </div>
  );
}
