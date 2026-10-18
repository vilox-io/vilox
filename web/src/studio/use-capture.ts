import {useCallback, useEffect, useRef, useState} from 'react';
import {z} from 'zod';
import {call} from '../api';
import {useWorkspace} from './workspace';
const ProxyStateSchema = z.object({
  state: z.string(),
  root: z.string(),
  reachable: z.boolean().optional(),
  proxy: z.string().optional(),
  workerId: z.string().optional(),
  workerPid: z.number().optional(),
  daemonId: z.string().optional(),
  caFingerprint256: z.string().optional(),
  cleanupConfirmed: z.boolean().optional(),
  legacy: z.boolean().optional(),
  error: z.string().optional(),
  selection: z.object({id: z.string(), rules: z.number(), schemaHash: z.string().optional()}).optional(),
  diagnostic: z.object({message: z.string()}).optional()
});
const AddressSchema = z.object({
  status: z.enum(['ready', 'ambiguous', 'unavailable']),
  candidates: z.array(z.object({interface: z.string(), host: z.string(), address: z.string()})),
  selected: z.object({interface: z.string(), host: z.string(), address: z.string()}).optional(),
  reason: z.string().optional()
});
const FlowSchema = z
  .object({
    id: z.string(),
    url: z.string().optional(),
    method: z.string().optional(),
    status: z.number().optional(),
    grpcStatus: z.union([z.string(), z.number()]).optional(),
    complete: z.boolean().optional(),
    ruleId: z.string().optional(),
    error: z.string().optional(),
    decodeError: z.string().optional(),
    truncated: z.boolean().optional(),
    startedAt: z.string().optional()
  })
  .passthrough();
const PageSchema = z.object({
  daemonId: z.string(),
  evidence: z.object({
    protocol: z.literal(1),
    workerId: z.string(),
    bodiesIncluded: z.literal(false),
    flows: z.array(FlowSchema),
    nextCursor: z.string().optional(),
    pendingWrites: z.number().optional()
  })
});
export function useCapture() {
  const {run} = useWorkspace();
  const [status, setStatus] = useState<z.infer<typeof ProxyStateSchema>>(),
    [addresses, setAddresses] = useState<z.infer<typeof AddressSchema>>(),
    [networkInterface, setInterface] = useState(''),
    [port, setPort] = useState(8899),
    [access, setAccess] = useState<'loopback' | 'any-client'>('loopback'),
    [error, setError] = useState(''),
    [page, setPage] = useState<z.infer<typeof PageSchema>>();
  const [selectedFlow, setSelectedFlow] = useState('');
  const mounted = useRef(true),
    generation = useRef(0);
  const read = useCallback(async () => {
    const current = ++generation.current;
    const proxy = ProxyStateSchema.parse(await call('proxy.status'));
    const listener = proxy.state === 'not_configured' ? port : Number(proxy.proxy?.split(':').at(-1));
    if (!Number.isInteger(listener) || listener < 1 || listener > 65535)
      throw new Error('代理监听端口尚未确认');
    const value = AddressSchema.parse(
      await call('network.addresses', {port: listener, interface: networkInterface || undefined})
    );
    if (mounted.current && current === generation.current) {
      setStatus(proxy);
      setAddresses(value);
      setError('');
    }
    return proxy;
  }, [port, networkInterface]);
  useEffect(() => {
    mounted.current = true;
    let disposed = false,
      timer: ReturnType<typeof setTimeout>;
    const update = async () => {
      try {
        await read();
      } catch (cause) {
        if (!disposed) setError(cause instanceof Error ? cause.message : String(cause));
      }
      if (!disposed) timer = setTimeout(update, 5000);
    };
    void update();
    return () => {
      disposed = true;
      mounted.current = false;
      generation.current++;
      clearTimeout(timer);
    };
  }, [read]);
  const refresh = () => run('读取代理状态', read);
  const manage = (operation: 'start' | 'stop') =>
    run(operation === 'start' ? '启动代理' : '停止代理', async () => {
      if (operation === 'start' && status?.state === 'not_configured')
        await call('proxy.setup', {port, access});
      const result = await call('proxy.' + operation);
      try {
        await read();
      } catch (cause) {
        setError('代理操作已确认，状态刷新失败：' + (cause instanceof Error ? cause.message : String(cause)));
      }
      return result;
    });
  const loadFlows = (next = false) =>
    run('读取流量索引', async () => {
      const currentCursor = next ? page?.evidence.nextCursor : undefined;
      if (next && !currentCursor) return;
      const value = PageSchema.parse(
        await call('proxy.evidence', {cursor: currentCursor || undefined, limit: 50})
      );
      if (status?.workerId && value.evidence.workerId !== status.workerId)
        throw new Error('代理工作进程已变化，请先刷新状态');
      setPage(value);
      setSelectedFlow(value.evidence.flows[0]?.id ?? '');
      return value;
    });
  return {
    status,
    addresses,
    networkInterface,
    setInterface,
    port,
    setPort,
    access,
    setAccess,
    error,
    page,
    selectedFlow,
    setSelectedFlow,
    refresh,
    readStatus: read,
    manage,
    loadFlows
  };
}
