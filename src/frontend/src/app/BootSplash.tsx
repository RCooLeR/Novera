export default function BootSplash() {
  return (
    <div className="boot-splash" role="status" aria-live="polite">
      <img src="/novera-logo.png" alt="" width={88} height={88} />
      <strong>Novera</strong>
      <span>Local-first AI workbench</span>
      <div className="boot-splash__track" aria-hidden="true" />
      <span className="boot-splash__status">Starting Novera…</span>
    </div>
  );
}
