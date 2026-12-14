import { useState, type FormEvent } from "react";
import JSON5 from "json5";
import { localizeDeviceReason } from "../../device-state";
import { Banner, Button, Dialog, Field, Input } from "../../ui";

type SigningMaterial = {
  storeFile: string;
  storePassword: string;
  keyAlias: string;
  keyPassword: string;
  certPath: string;
  profile: string;
  signAlg?: string;
};

type DevEcoProfile = {
  app?: {
    products?: { name: string; signingConfig?: string }[];
    signingConfigs?: { name: string; material?: Partial<SigningMaterial> & { certpath?: string } }[];
  };
};

function signingMaterial(text: string): SigningMaterial {
  let project: DevEcoProfile | null;
  try {
    project = JSON5.parse(text) as DevEcoProfile | null;
  } catch {
    throw new Error("无法读取 DevEco 项目的 build-profile.json5。");
  }
  const products = project?.app?.products;
  const configs = project?.app?.signingConfigs;
  const configName = Array.isArray(products)
    ? products.find(product => product?.name === "default")?.signingConfig
    : undefined;
  const config = Array.isArray(configs)
    ? configName
      ? configs.find(entry => entry?.name === configName)
      : configs.length === 1 ? configs[0] : undefined
    : undefined;
  const material = config?.material;
  const certPath = material?.certpath ?? material?.certPath;
  const { storeFile, storePassword, keyAlias, keyPassword, profile, signAlg } = material ?? {};
  if (!storeFile || !storePassword || !keyAlias || !keyPassword || !certPath || !profile ||
      [storeFile, storePassword, keyAlias, keyPassword, certPath, profile].some(value => typeof value !== "string")) {
    throw new Error("默认产品缺少完整的调试签名。请在 DevEco 的 Signing Configs 中生成并保存配置。");
  }
  return { storeFile, storePassword, keyAlias, keyPassword, certPath, profile, signAlg };
}

function isLocalAbsolute(path: string) {
  return path.startsWith("/") || path.startsWith("~/");
}

export function HarmonySigning({ deviceId, bundleId, onClose, onImported }: {
  deviceId: string;
  bundleId?: string;
  onClose: () => void;
  onImported: () => void;
}) {
  const [file, setFile] = useState<File>();
  const [material, setMaterial] = useState<SigningMaterial>();
  const [directory, setDirectory] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  async function submit(event: FormEvent) {
    event.preventDefault();
    if (!file || busy) return;
    setBusy(true);
    setError("");
    try {
      if (file.size > 1 << 20) throw new Error("DevEco 项目配置文件超过 1 MB。");
      const signing = material ?? signingMaterial(await file.text());
      const relative = [signing.storeFile, signing.certPath, signing.profile].some(path => !isLocalAbsolute(path));
      const root = directory.trim();
      if (relative && !isLocalAbsolute(root)) {
        setMaterial(signing);
        setError("签名配置使用相对路径。请输入 build-profile.json5 所在目录的绝对路径。");
        return;
      }
      const resolve = (path: string) => isLocalAbsolute(path) ? path : `${root}/${path}`;
      const response = await fetch("/__vilox/harmony-signing", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          deviceId,
          ...(bundleId ? { bundleId } : {}),
          signing: { ...signing, storeFile: resolve(signing.storeFile),
            certPath: resolve(signing.certPath), profile: resolve(signing.profile) },
        }),
      });
      if (!response.ok) throw new Error(localizeDeviceReason(await response.text()));
      onImported();
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : "无法导入鸿蒙调试签名。");
    } finally {
      setBusy(false);
    }
  }

  return (
    <Dialog open onClose={() => { if (!busy) onClose(); }} title={bundleId ? "导入应用签名" : "导入执行器签名"}
      footer={<>
        <Button variant="secondary" disabled={busy} onClick={onClose}>取消</Button>
        <Button variant="primary" type="submit" form="harmony-signing" disabled={!file || busy}>
          {busy ? "正在验证签名" : "验证并导入"}
        </Button>
      </>}>
      <form id="harmony-signing" onSubmit={submit}>
        {bundleId
          ? <p>在 DevEco Studio 打开应用项目，连接这台真机。在 Project Structure → Signing Configs 为应用包名 <code>{bundleId}</code> 生成并保存调试签名。</p>
          : (
            <p>
              <a href="/vilox-harmony.zip" download>下载执行器项目</a>，解压后用 DevEco Studio 打开 <code>harmony</code> 文件夹。
              连接这台真机，在 Project Structure → Signing Configs 为 <code>dev.vilox.mobile</code> 勾选自动签名并保存。
            </p>
          )}
        <Field label="DevEco 项目的 build-profile.json5">
          <Input type="file" accept=".json5,.json" disabled={busy} onChange={event => {
            setFile(event.currentTarget.files?.[0]);
            setMaterial(undefined);
            setDirectory("");
            setError("");
          }} />
        </Field>
        {material && <Field label="DevEco 项目目录">
          <Input value={directory} disabled={busy} onChange={event => setDirectory(event.currentTarget.value)} />
        </Field>}
        {error && <Banner tone="err">{error}</Banner>}
      </form>
    </Dialog>
  );
}
