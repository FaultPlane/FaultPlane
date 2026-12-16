import AdminConsolePage from "@/components/admin/AdminConsolePage";
import DockerSandboxPlayground from "@/components/runtime/DockerSandboxPlayground";

export default function Page() {
  return (
    <>
      <DockerSandboxPlayground />
      <AdminConsolePage
        eyebrow="FaultPlane Pro"
        title="Failure Lab"
        description="Design controlled failure experiments. Use the local Docker Compose sandbox above or connect a live runtime."
        kind="lab"
      />
    </>
  );
}
