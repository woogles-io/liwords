import React from "react";
import { PettableDog } from "../shared/pettable_dog";
import woogles from "../assets/woogles.png";
import { Row, Col } from "antd";

export const ClosedAccount = React.memo(() => {
  return (
    <div className="closed-account">
      <h3>Your account will be closed</h3>
      <div>
        The Woogles team has been notified of your request to close your
        account.
      </div>
      <Row>
        <Col>
          <PettableDog src={woogles} className="woogles" alt="Woogles" />
        </Col>
        <Col className="thanks">Thanks for using Woogles.io!</Col>
      </Row>
    </div>
  );
});
