import {useEffect, useRef, useState} from 'react';
import {call} from '../api';
import {
  defaultStudioPreferences,
  StudioPreferencesSchema,
  type StudioPreferences
} from '../../../src/studio-preferences';

/** Preferences belong to the workspace, independent of the desktop's ephemeral HTTP port. */
export function usePreferences() {
  const [preferences, setPreferences] = useState<StudioPreferences>({...defaultStudioPreferences});
  const [loaded, setLoaded] = useState(false),
    [storageError, setStorageError] = useState('');
  const mounted = useRef(true),
    writable = useRef(false),
    writes = useRef(Promise.resolve());
  useEffect(() => {
    mounted.current = true;
    let disposed = false;
    void call('workspace.preferences.get')
      .then((value) => {
        if (disposed) return;
        setPreferences(StudioPreferencesSchema.parse(value));
        writable.current = true;
        setLoaded(true);
      })
      .catch((cause) => {
        if (disposed) return;
        setStorageError(
          '偏好读取失败，本次更改不会保存。请重新加载工作区：' +
            (cause instanceof Error ? cause.message : String(cause))
        );
        setLoaded(true);
      });
    return () => {
      disposed = true;
      mounted.current = false;
    };
  }, []);
  useEffect(() => {
    document.documentElement.dataset.reduceMotion = String(preferences.reduceMotion);
    if (!loaded || !writable.current) return;
    const selected = {...preferences};
    writes.current = writes.current
      .then(async () => {
        const saved = StudioPreferencesSchema.parse(await call('workspace.preferences.save', selected));
        if (JSON.stringify(saved) !== JSON.stringify(selected)) throw new Error('保存回执与提交的偏好不同');
        if (mounted.current) setStorageError('');
      })
      .catch((cause) => {
        if (mounted.current)
          setStorageError('偏好尚未确认保存：' + (cause instanceof Error ? cause.message : String(cause)));
      });
  }, [preferences, loaded]);
  return {preferences, setPreferences, storageError, loaded};
}
