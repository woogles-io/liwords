import React, { useEffect } from "react";
import { Form, Input, Button, Card, Space, Switch, App, Spin } from "antd";
import { Link, useNavigate, useParams } from "react-router";
import { useQuery, useMutation } from "@connectrpc/connect-query";
import { TopBar } from "../navigation/topbar";
import { useLoginStateStoreContext } from "../store/store";
import { hasPermission, Perm } from "../mod/perms";
import {
  getBroadcast,
  updateBroadcast,
} from "../gen/api/proto/broadcast_service/broadcast_service-BroadcastService_connectquery";
import { flashError } from "../utils/hooks/connect";

const { TextArea } = Input;

export const EditBroadcast: React.FC = () => {
  const { slug } = useParams<{ slug: string }>();
  const navigate = useNavigate();
  const { loginState } = useLoginStateStoreContext();
  const { notification } = App.useApp();
  const [form] = Form.useForm();

  const { data, isLoading } = useQuery(
    getBroadcast,
    { slug: slug ?? "", division: "" },
    { enabled: !!slug },
  );

  const broadcast = data?.broadcast;

  const canEdit =
    loginState.loggedIn &&
    (hasPermission(loginState.permissions, Perm.CanManageBroadcasts) ||
      !!data?.directorUsernames.includes(loginState.username));
  useEffect(() => {
    if (!broadcast) return;
    form.setFieldsValue({
      name: broadcast.name,
      description: broadcast.description,
      active: broadcast.active,
    });
  }, [broadcast, form]);

  const updateMutation = useMutation(updateBroadcast, {
    onSuccess: () => {
      notification.success({ message: "Broadcast updated" });
      navigate(`/broadcasts/${slug}`);
    },
    onError: (e) => flashError(e),
  });

  if (isLoading) {
    return (
      <div>
        <TopBar />
        <div style={{ textAlign: "center", marginTop: 80 }}>
          <Spin size="large" />
        </div>
      </div>
    );
  }

  if (!broadcast || !canEdit) {
    return (
      <div>
        <TopBar />
        <p style={{ padding: 24 }}>Not authorized.</p>
      </div>
    );
  }

  const onFinish = (vals: {
    name: string;
    description?: string;
    active: boolean;
  }) =>
    updateMutation.mutate({
      slug: broadcast.slug,
      name: vals.name,
      description: vals.description ?? "",
      active: vals.active,
      // A server from before feeds saves these too. Remove this once none runs.
      ...(data?.feeds.length === 0 && {
        broadcastUrl: broadcast.broadcastUrl,
        broadcastUrlFormat: broadcast.broadcastUrlFormat,
        pollIntervalSeconds: broadcast.pollIntervalSeconds,
        pollStartTime: broadcast.pollStartTime,
        pollEndTime: broadcast.pollEndTime,
        lexicon: broadcast.lexicon,
        boardLayout: broadcast.boardLayout,
        letterDistribution: broadcast.letterDistribution,
        challengeRule: broadcast.challengeRule,
      }),
    });

  return (
    <div>
      <TopBar />
      <div style={{ maxWidth: 640, margin: "32px auto", padding: "0 16px" }}>
        <Card title={`Edit Broadcast: ${broadcast.name}`}>
          <Form form={form} layout="vertical" onFinish={onFinish}>
            <Form.Item label="Slug">
              <Input value={slug} disabled />
            </Form.Item>
            <Form.Item label="Name" name="name" rules={[{ required: true }]}>
              <Input />
            </Form.Item>
            <Form.Item label="Description" name="description">
              <TextArea rows={3} />
            </Form.Item>
            <p>
              Its feeds, poll times, dictionaries and challenge rules are in the
              Feeds tab of the Director Panel, on{" "}
              <Link to={`/broadcasts/${broadcast.slug}`}>its page</Link>.
            </p>
            <Form.Item label="Active" name="active" valuePropName="checked">
              <Switch />
            </Form.Item>
            <Form.Item>
              <Space>
                <Button
                  type="primary"
                  htmlType="submit"
                  loading={updateMutation.isPending}
                >
                  Save
                </Button>
                <Button onClick={() => navigate(`/broadcasts/${slug}`)}>
                  Cancel
                </Button>
              </Space>
            </Form.Item>
          </Form>
        </Card>
      </div>
    </div>
  );
};
