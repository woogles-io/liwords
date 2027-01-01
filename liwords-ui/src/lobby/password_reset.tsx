import React, { useRef, useState } from "react";
import { Row, Col, Input, Form, Alert, Button } from "antd";
import { TopBar } from "../navigation/topbar";
import { connectErrorMessage, useClient } from "../utils/hooks/connect";
import { AuthenticationService } from "../gen/api/proto/user_service/user_service_pb";

const layout = {
  labelCol: {
    span: 8,
  },
  wrapperCol: {
    span: 12,
  },
};
const tailLayout = {
  wrapperCol: {
    offset: 8,
    span: 12,
  },
};

export const PasswordReset = () => {
  const [err, setErr] = useState("");
  const [sentTo, setSentTo] = useState("");
  const [submitting, setSubmitting] = useState(false);
  // State updates land after a re-render; the ref stops a second click that
  // comes before it. Each request counts against a per-browser email limit.
  const submittingRef = useRef(false);
  const authClient = useClient(AuthenticationService);

  const onFinish = async (values: { [key: string]: string }) => {
    if (submittingRef.current) {
      return;
    }
    submittingRef.current = true;
    setSubmitting(true);
    setErr("");
    try {
      await authClient.resetPasswordStep1({ email: values.email });
      setSentTo(values.email);
    } catch (e) {
      setErr(connectErrorMessage(e));
    } finally {
      submittingRef.current = false;
      setSubmitting(false);
    }
  };

  return (
    <>
      <Row>
        <Col span={24}>
          <TopBar />
          {sentTo !== "" ? (
            // The form goes away once the email is sent, so nobody clicks
            // Submit again while they wait for it.
            <Row style={{ marginTop: 20 }}>
              <Col {...tailLayout.wrapperCol}>
                <Alert
                  type="success"
                  message="Check your email"
                  description={`We sent a link to reset your password to ${sentTo}. It can take a few minutes to arrive; check your spam folder too.`}
                />
                <Button
                  type="link"
                  style={{ paddingLeft: 0 }}
                  onClick={() => setSentTo("")}
                >
                  Use a different email address
                </Button>
              </Col>
            </Row>
          ) : (
            <Form
              {...layout}
              name="resetpassword"
              onFinish={onFinish}
              style={{ marginTop: 20 }}
            >
              <Form.Item
                label="Email address"
                name="email"
                rules={[
                  {
                    required: true,
                    message: "Please input your email address!",
                  },
                ]}
              >
                <Input />
              </Form.Item>

              <Form.Item {...tailLayout}>
                <Button type="primary" htmlType="submit" loading={submitting}>
                  Submit
                </Button>
              </Form.Item>
            </Form>
          )}
        </Col>
      </Row>

      {err !== "" ? <Alert message={err} type="error" /> : null}
    </>
  );
};
